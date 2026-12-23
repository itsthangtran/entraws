//go:build !windows

package secret

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func silentStore(t *testing.T) *Store {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(sleepVariable, "1")
	return &Store{backend{program: self}}
}

// Windows has no such test: DPAPI is a call in this process, not a program to wait for.
func TestGivesUpWhenTheStoreDoesNotAnswerInTime(t *testing.T) {
	store := silentStore(t)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err := store.Get(ctx, "x")
	if err == nil || !strings.Contains(err.Error(), "is locked") {
		t.Fatalf("got %v", err)
	}
	if waited := time.Since(start); waited > 2*time.Second {
		t.Fatalf("waited %s", waited)
	}
}

func TestReturnsTheCauseOfAnInterrupt(t *testing.T) {
	store := silentStore(t)
	interrupted := errors.New("interrupted")
	ctx, cancel := context.WithCancelCause(t.Context())
	time.AfterFunc(100*time.Millisecond, func() { cancel(interrupted) })
	if _, _, err := store.Get(ctx, "x"); !errors.Is(err, interrupted) {
		t.Fatalf("got %v", err)
	}
}
