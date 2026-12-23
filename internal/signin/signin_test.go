package signin

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/itsthangtran/entraws/internal/awsconfig"
	"github.com/itsthangtran/entraws/internal/browser"
	"github.com/itsthangtran/entraws/internal/saml"
	"github.com/itsthangtran/entraws/internal/sts"
	"github.com/itsthangtran/entraws/internal/usererr"
)

var (
	errClosedWindow = usererr.Wrap(browser.ErrCancelled, "Sign-in was cancelled.")
	errSlowUser     = usererr.Wrap(browser.ErrTimeout, "Sign-in timed out.")
	testResponse    = base64.StdEncoding.EncodeToString([]byte(
		`<Attribute Name="https://aws.amazon.com/SAML/Attributes/Role"><AttributeValue>` + roleARN +
			`,arn:aws:iam::123456789012:saml-provider/entra</AttributeValue></Attribute>`))
)

// world stands in for the browser, AWS and the key store.
type world struct {
	Deps
	mu     sync.Mutex
	stored string
	// windows has one entry per browser start: true for a start without a window.
	windows []bool
	// reads are the times that the store got to answer.
	reads []time.Duration
	// captureError decides how a browser start ends.
	captureError func(headless bool) error
}

func newWorld(t *testing.T) *world {
	w := &world{captureError: func(bool) error { return nil }}
	w.Deps = Deps{
		Dir: t.TempDir(),
		CaptureSAML: func(_ context.Context, options browser.Options) (string, error) {
			w.windows = append(w.windows, options.Headless)
			if err := w.captureError(options.Headless); err != nil {
				return "", err
			}
			return testResponse, nil
		},
		AssumeRole: func(context.Context, awsconfig.Profile, saml.Role, string) (sts.Credentials, error) {
			return testKeys(expiresIn(time.Hour), testProfile()).Credentials, nil
		},
		GetSecret: func(ctx context.Context, _ string) (string, bool, error) {
			deadline, ok := ctx.Deadline()
			if !ok {
				t.Error("a read has no time limit")
			}
			w.reads = append(w.reads, time.Until(deadline).Round(time.Millisecond))
			w.mu.Lock()
			defer w.mu.Unlock()
			return w.stored, w.stored != "", nil
		},
		SetSecret: func(_ context.Context, _, value string) error {
			w.stored = value
			return nil
		},
	}
	return w
}

func onlyHeadless(err error) func(bool) error {
	return func(headless bool) error {
		if headless {
			return err
		}
		return nil
	}
}

func always(err error) func(bool) error { return func(bool) error { return err } }

func (w *world) expectRenew(t *testing.T, ctx context.Context, afterFailureID string, want bool) {
	t.Helper()
	if got, err := w.Renew(ctx, testProfile(), afterFailureID); err != nil || got != want {
		t.Fatalf("got %t, %v", got, err)
	}
}

func (w *world) expectWindows(t *testing.T, want ...bool) {
	t.Helper()
	if !slices.Equal(w.windows, want) {
		t.Fatalf("browser starts %v, want %v", w.windows, want)
	}
}

func (w *world) clear(t *testing.T) {
	t.Helper()
	w.windows, w.stored = nil, ""
	if err := clearFailure(w.Dir, "stage"); err != nil {
		t.Fatal(err)
	}
}

func TestRenewsWithoutAWindow(t *testing.T) {
	w := newWorld(t)
	record(t, w.Dir, "old problem", false)
	w.expectRenew(t, t.Context(), lastFailure(t, w.Dir, "stage").ID, true)
	w.expectWindows(t, true)
	if last := lastFailure(t, w.Dir, "stage"); last != nil {
		t.Errorf("the failure is left: %+v", last)
	}
	if !strings.HasSuffix(w.stored, "|"+Fingerprint(testProfile())) {
		t.Errorf("stored %s", w.stored)
	}
}

func TestAWorkerGivesItsFirstReadTenSeconds(t *testing.T) {
	w := newWorld(t)
	synctest.Test(t, func(t *testing.T) {
		w.stored = EncodeKeys(testKeys(expiresIn(time.Hour), testProfile()))
		w.expectRenew(t, t.Context(), NoFailure, true)
	})
	if !slices.Equal(w.reads, []time.Duration{10 * time.Second}) {
		t.Fatalf("got %v", w.reads)
	}
}

func TestALoginByHandRecordsACooldownOnlyForAClosedOrTimedOutWindow(t *testing.T) {
	w := newWorld(t)
	for _, failure := range []error{errClosedWindow, errSlowUser} {
		w.clear(t)
		w.captureError = always(failure)
		if _, err := w.SignIn(t.Context(), testProfile()); !errors.Is(err, failure) {
			t.Fatalf("got %v", err)
		}
		if last := lastFailure(t, w.Dir, "stage"); last == nil || !last.Cooldown || last.Message != failure.Error() {
			t.Fatalf("got %+v", last)
		}
	}
	w.clear(t)
	other := usererr.New("Cannot reach")
	w.captureError = always(other)
	if _, err := w.SignIn(t.Context(), testProfile()); !errors.Is(err, other) {
		t.Fatalf("got %v", err)
	}
	if last := lastFailure(t, w.Dir, "stage"); last != nil {
		t.Fatalf("got %+v", last)
	}
}

func TestAClosedLoginWindowStopsTheWorkerThatWaitsForIt(t *testing.T) {
	w := newWorld(t)
	w.captureError = always(errClosedWindow)
	if _, err := w.SignIn(t.Context(), testProfile()); !errors.Is(err, browser.ErrCancelled) {
		t.Fatalf("got %v", err)
	}
	w.captureError = always(nil)
	w.expectRenew(t, t.Context(), NoFailure, false)
	w.expectWindows(t, false)
}

func TestOpensAWindowWhenTheSavedSessionIsRefused(t *testing.T) {
	w := newWorld(t)
	for _, failure := range []error{errSlowUser, errClosedWindow} {
		w.clear(t)
		w.captureError = onlyHeadless(failure)
		w.expectRenew(t, t.Context(), NoFailure, true)
		w.expectWindows(t, true, false)
	}
}

func TestAQueuedWorkerDoesNotSignInAgain(t *testing.T) {
	w := newWorld(t)
	w.stored = EncodeKeys(testKeys(expiresIn(time.Hour), testProfile()))
	w.expectRenew(t, t.Context(), NoFailure, true)
	w.stored = ""
	record(t, w.Dir, "new problem", false)
	w.expectRenew(t, t.Context(), NoFailure, false)
	w.expectWindows(t)
	if last := lastFailure(t, w.Dir, "stage"); last.Message != "new problem" {
		t.Fatalf("got %+v", last)
	}
}

func TestRecordsWhyARenewalFailed(t *testing.T) {
	interrupted, cancel := context.WithCancelCause(t.Context())
	cancel(errors.New("interrupted"))
	for _, c := range []struct {
		title    string
		ctx      context.Context
		failure  func(bool) error
		overSSH  bool
		message  string
		cooldown bool
		windows  []bool
	}{
		{"unreachable", t.Context(), always(usererr.New("Cannot reach")), false, `^Cannot reach$`, false, []bool{true}},
		{"closed", t.Context(), always(errClosedWindow), false, `^Sign-in was cancelled\.$`, true, []bool{true, false}},
		{"timed out", t.Context(), always(errSlowUser), false, `^Sign-in timed out\.$`, true, []bool{true, false}},
		{"unexpected", t.Context(), always(errors.New("raw secret")), false, `^Sign-in failed\. Run: entraws login --profile stage$`, false, []bool{true}},
		{"over SSH", t.Context(), onlyHeadless(errSlowUser), true, `needs a browser window`, false, []bool{true}},
		{"interrupted", interrupted, always(nil), false, `^Sign-in failed\.`, false, nil},
	} {
		t.Run(c.title, func(t *testing.T) {
			w := newWorld(t)
			w.captureError, w.OverSSH = c.failure, c.overSSH
			w.expectRenew(t, c.ctx, NoFailure, false)
			w.expectWindows(t, c.windows...)
			last := lastFailure(t, w.Dir, "stage")
			if last == nil || !regexp.MustCompile(c.message).MatchString(last.Message) || last.Cooldown != c.cooldown {
				t.Fatalf("got %+v", last)
			}
		})
	}
}

func TestALoginByHandAlwaysOpensTheWindowAndStoresTheKeys(t *testing.T) {
	w := newWorld(t)
	w.stored = EncodeKeys(testKeys(expiresIn(time.Hour), testProfile()))
	before := w.stored
	record(t, w.Dir, "Sign-in was cancelled.", true)
	time.Sleep(2 * time.Millisecond)
	got, err := w.SignIn(t.Context(), testProfile())
	if err != nil || got.RoleARN != roleARN || !strings.Contains(w.stored, got.Expiration) || w.stored == before {
		t.Fatalf("got %+v, %v", got, err)
	}
	w.expectWindows(t, false)
	if last := lastFailure(t, w.Dir, "stage"); last != nil {
		t.Fatalf("got %+v", last)
	}
}

func TestStoresNothingAfterAnInterrupt(t *testing.T) {
	w := newWorld(t)
	interrupted := errors.New("interrupted")
	ctx, cancel := context.WithCancelCause(t.Context())
	assumeRole := w.AssumeRole
	w.AssumeRole = func(ctx context.Context, profile awsconfig.Profile, role saml.Role, response string) (sts.Credentials, error) {
		cancel(interrupted)
		return assumeRole(ctx, profile, role, response)
	}
	if _, err := w.SignIn(ctx, testProfile()); !errors.Is(err, interrupted) {
		t.Fatalf("got %v", err)
	}
	if w.stored != "" {
		t.Fatal("the keys were stored")
	}
}

func TestAnInterruptOfALiveSignInDoesNotPauseTheNextOne(t *testing.T) {
	requested := make(chan struct{}, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "waiting")
		requested <- struct{}{}
	}))
	defer server.Close()
	defer server.CloseClientConnections()
	w := newWorld(t)
	dir, err := os.MkdirTemp("", "entraws-test-")
	if err != nil {
		t.Fatal(err)
	}
	w.Dir = dir
	t.Cleanup(func() {
		for range 50 {
			if os.RemoveAll(dir) == nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	})
	w.CaptureSAML = func(ctx context.Context, options browser.Options) (string, error) {
		options.URL, options.Headless = server.URL, true
		return browser.CaptureSAML(ctx, options)
	}
	interrupted := errors.New("interrupted")
	ctx, cancel := context.WithCancelCause(t.Context())
	go func() {
		<-requested
		cancel(interrupted)
	}()
	if _, err := w.SignIn(ctx, testProfile()); !errors.Is(err, interrupted) {
		t.Fatalf("got %v", err)
	}
	if files, err := filepath.Glob(filepath.Join(dir, "failure-*")); err != nil || len(files) > 0 {
		t.Fatalf("got %v, %v", files, err)
	}
}
