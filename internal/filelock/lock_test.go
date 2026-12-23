package filelock

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"testing/synctest"
	"time"
)

const (
	dirVariable  = "ENTRAWS_TEST_LOCK_DIR"
	holdVariable = "ENTRAWS_TEST_LOCK_HOLD"
)

// The test binary run again holds the lock, because locks do not exclude callers in one process.
func TestMain(m *testing.M) {
	dir := os.Getenv(dirVariable)
	if dir == "" {
		os.Exit(m.Run())
	}
	hold, err := time.ParseDuration(os.Getenv(holdVariable))
	if err == nil {
		err = With(context.Background(), dir, func() error {
			fmt.Println("held")
			time.Sleep(hold)
			fmt.Println("finished")
			return nil
		})
	}
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}

func startHolder(t *testing.T, dir string, hold time.Duration) (*exec.Cmd, *bufio.Scanner) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self)
	cmd.Env = append(os.Environ(), dirVariable+"="+dir, holdVariable+"="+hold.String())
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	lines := bufio.NewScanner(out)
	expectLine(t, lines, "held")
	return cmd, lines
}

func expectLine(t *testing.T, lines *bufio.Scanner, want string) {
	t.Helper()
	if !lines.Scan() || lines.Text() != want {
		t.Fatalf("got %q, want %q", lines.Text(), want)
	}
}

func TestTakesTheLockAfterItsHolderIsKilled(t *testing.T) {
	dir := t.TempDir()
	holder, _ := startHolder(t, dir, time.Minute)
	killed := make(chan time.Time, 1)
	time.AfterFunc(400*time.Millisecond, func() {
		killed <- time.Now()
		_ = holder.Process.Kill()
	})
	var taken time.Time
	if err := With(t.Context(), dir, func() error { taken = time.Now(); return nil }); err != nil {
		t.Fatal(err)
	}
	select {
	case at := <-killed:
		if waited := taken.Sub(at); waited < 0 || waited > 2*time.Second {
			t.Fatalf("taken %s after the kill", waited)
		}
	default:
		t.Fatal("taken while the holder was alive")
	}
}

func TestWaitsForAHolderThatFinishes(t *testing.T) {
	dir := t.TempDir()
	start := time.Now()
	_, lines := startHolder(t, dir, time.Second)
	if err := With(t.Context(), dir, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < time.Second {
		t.Fatal("the holder had not finished")
	}
	expectLine(t, lines, "finished")
}

func TestReleasesTheLockWhenTheWorkFails(t *testing.T) {
	dir := t.TempDir()
	broken := errors.New("broken")
	if err := With(t.Context(), dir, func() error { return broken }); !errors.Is(err, broken) {
		t.Fatalf("got %v", err)
	}
	startHolder(t, dir, 0)
}

func TestStopsWaitingWhenInterrupted(t *testing.T) {
	dir := t.TempDir()
	startHolder(t, dir, time.Minute)
	interrupted := errors.New("interrupted")
	ctx, cancel := context.WithCancelCause(t.Context())
	time.AfterFunc(300*time.Millisecond, func() { cancel(interrupted) })
	if err := With(ctx, dir, func() error { return nil }); !errors.Is(err, interrupted) {
		t.Fatalf("got %v", err)
	}
}

func TestGivesUpWhenTheHolderKeepsTheLock(t *testing.T) {
	dir := t.TempDir()
	startHolder(t, dir, time.Minute)
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		if err := With(t.Context(), dir, func() error { return nil }); !errors.Is(err, ErrTimeout) {
			t.Fatalf("got %v", err)
		}
		if waited := time.Since(start); waited != maxWait {
			t.Fatalf("waited %s", waited)
		}
	})
}
