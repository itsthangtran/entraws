package signin

import (
	"context"
	"encoding/json/v2"
	"errors"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/itsthangtran/entraws/internal/usererr"
)

func (w *world) command(startWorker func(string) error) CommandDeps {
	return CommandDeps{Dir: w.Dir, GetSecret: w.GetSecret, StartWorker: startWorker}
}

func idle(string) error { return nil }

func noWorker(t *testing.T) func(string) error {
	return func(string) error {
		t.Error("a worker was started")
		return nil
	}
}

func (w *world) expectKeys(t *testing.T, startWorker func(string) error, expiration string) {
	t.Helper()
	text, err := w.command(startWorker).Credentials(t.Context(), testProfile())
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatal(err)
	}
	if got["AccessKeyId"] != "ASIAEXAMPLE" || got["Expiration"] != expiration {
		t.Fatalf("got %s", text)
	}
}

func (w *world) expectError(t *testing.T, startWorker func(string) error, part string) {
	t.Helper()
	text, err := w.command(startWorker).Credentials(t.Context(), testProfile())
	if shown, ok := errors.AsType[*usererr.Error](err); !ok || !strings.Contains(shown.Error(), part) {
		t.Fatalf("got %q, %v", text, err)
	}
}

const unfinished = "Finish signing in in the browser window, then run your command again."

func TestPrintsFreshStoredKeysWithoutAWorker(t *testing.T) {
	w := newWorld(t)
	expiration := expiresIn(time.Hour)
	w.stored = EncodeKeys(testKeys(expiration, testProfile()))
	w.expectKeys(t, noWorker(t), expiration)
}

func TestWaitsForTheKeysOfTheWorker(t *testing.T) {
	w := newWorld(t)
	synctest.Test(t, func(t *testing.T) {
		w.stored = "damaged"
		expiration := expiresIn(time.Hour)
		w.expectKeys(t, func(after string) error {
			if after != NoFailure {
				t.Errorf("after %s", after)
			}
			time.AfterFunc(700*time.Millisecond, func() {
				w.mu.Lock()
				defer w.mu.Unlock()
				w.stored = EncodeKeys(testKeys(expiration, testProfile()))
			})
			return nil
		}, expiration)
	})
}

func TestReportsANewFailureAndIgnoresTheOldOne(t *testing.T) {
	w := newWorld(t)
	synctest.Test(t, func(t *testing.T) {
		record(t, w.Dir, "old problem", false)
		old := lastFailure(t, w.Dir, "stage")
		w.expectError(t, func(after string) error {
			if after != old.ID {
				t.Errorf("after %s", after)
			}
			time.AfterFunc(700*time.Millisecond, func() { record(t, w.Dir, "new problem", false) })
			return nil
		}, "new problem")
	})
}

func TestAsksTheUserToFinishWhenTimeRunsOut(t *testing.T) {
	w := newWorld(t)
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		w.expectError(t, idle, unfinished)
		if waited := time.Since(start); waited < 48*time.Second || waited > commandLimit {
			t.Fatalf("waited %s", waited)
		}
	})
}

func TestGivesEachReadTenSecondsButStaysWithinTheTimeLeft(t *testing.T) {
	w := newWorld(t)
	synctest.Test(t, func(t *testing.T) {
		w.expectError(t, idle, unfinished)
	})
	for i, timeout := range w.reads {
		left := commandLimit - time.Duration(i)*pollInterval
		if want := min(10*time.Second, left); timeout != want {
			t.Fatalf("read %d got %s, want %s", i, timeout, want)
		}
	}
}

func TestAlwaysGivesTheStoreAtLeastASecondToAnswer(t *testing.T) {
	w := newWorld(t)
	get := w.GetSecret
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		command := w.command(idle)
		command.GetSecret = func(ctx context.Context, account string) (string, bool, error) {
			value, found, err := get(ctx, account)
			time.Sleep(900 * time.Millisecond)
			return value, found, err
		}
		if _, err := command.Credentials(t.Context(), testProfile()); err == nil {
			t.Fatal("no error")
		}
		if waited := time.Since(start); waited > commandLimit {
			t.Fatalf("waited %s", waited)
		}
	})
	for i, timeout := range w.reads {
		if timeout < time.Second {
			t.Fatalf("read %d of %d got %s", i, len(w.reads), timeout)
		}
	}
}

func TestReportsALockedStoreAtOnce(t *testing.T) {
	w := newWorld(t)
	command := w.command(noWorker(t))
	locked := usererr.New("The Keychain is locked.")
	command.GetSecret = func(context.Context, string) (string, bool, error) { return "", false, locked }
	if _, err := command.Credentials(t.Context(), testProfile()); !errors.Is(err, locked) {
		t.Fatalf("got %v", err)
	}
}

func TestCoolsDownAfterTheUserClosesTheWindow(t *testing.T) {
	w := newWorld(t)
	for _, message := range []string{"Sign-in was cancelled.", "Any other text."} {
		record(t, w.Dir, message, true)
		w.expectError(t, noWorker(t), message+"\nRun: entraws login --profile stage")
	}
	expectWorker := func(t *testing.T) {
		t.Helper()
		started := false
		w.expectError(t, func(string) error { started = true; return nil }, unfinished)
		if !started {
			t.Fatal("no worker was started")
		}
	}
	synctest.Test(t, func(t *testing.T) {
		record(t, w.Dir, "Sign-in was cancelled.", false)
		expectWorker(t)
		for _, offset := range []time.Duration{-11 * time.Minute, time.Minute} {
			text, err := json.Marshal(failure{"x", time.Now().Add(offset).UnixMilli(), "Sign-in timed out.", true})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(failurePath(w.Dir, "stage"), text, 0o600); err != nil {
				t.Fatal(err)
			}
			expectWorker(t)
		}
	})
}

func TestFallsBackToKeysThatStillWorkWhenTheRenewalFails(t *testing.T) {
	w := newWorld(t)
	synctest.Test(t, func(t *testing.T) {
		failNow := func(string) error { return recordFailure(w.Dir, "stage", "Sign-in was cancelled.", true) }
		profile, other := testProfile(), testProfile()
		other.RoleARN += "-other"
		expiration := expiresIn(10 * time.Minute)
		w.stored = EncodeKeys(testKeys(expiration, profile))
		w.expectKeys(t, failNow, expiration)
		w.expectKeys(t, noWorker(t), expiration)
		w.clear(t)
		w.stored = EncodeKeys(testKeys(expiration, profile))
		w.expectKeys(t, idle, expiration)

		for _, unusable := range []Keys{testKeys(expiresIn(-time.Minute), profile), testKeys(expiration, other)} {
			w.clear(t)
			w.stored = EncodeKeys(unusable)
			w.expectError(t, failNow, "was cancelled")
		}
	})
}
