// Package filelock lets one entraws process at a time sign in.
package filelock

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/itsthangtran/entraws/internal/usererr"
)

const (
	// The bytes that SQLite locks, so entraws 1.1.0 and this version exclude each other.
	offset = 0x40000000
	length = 512

	retryDelay = 250 * time.Millisecond
	// Longer than one renewal with two browser starts and a full sign-in window.
	maxWait = 540 * time.Second
)

// ErrTimeout means that another process kept the lock.
var ErrTimeout = usererr.New("Another sign-in is still running")

// With runs fn while this process holds the lock in dir. The system releases
// the lock when the process ends. Calls in one process must not overlap: closing
// any handle of the file drops the lock on macOS and Linux.
func With(ctx context.Context, dir string, fn func() error) (err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(dir, "lock.db"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
	}()
	if err := acquire(ctx, file); err != nil {
		return err
	}
	defer func() {
		if unlockErr := unlock(file); err == nil {
			err = unlockErr
		}
	}()
	return fn()
}

func acquire(ctx context.Context, file *os.File) error {
	deadline := time.Now().Add(maxWait)
	for {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if locked, err := tryLock(file); locked || err != nil {
			return err
		}
		if !time.Now().Before(deadline) {
			return ErrTimeout
		}
		select {
		case <-ctx.Done():
		case <-time.After(retryDelay):
		}
	}
}
