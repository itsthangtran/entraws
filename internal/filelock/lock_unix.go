//go:build !windows

package filelock

import (
	"errors"
	"io"
	"os"
	"syscall"
)

func setLock(file *os.File, kind int16) error {
	return syscall.FcntlFlock(file.Fd(), syscall.F_SETLK, &syscall.Flock_t{
		Type: kind, Whence: io.SeekStart, Start: offset, Len: length,
	})
}

// tryLock reports false when another process holds the lock.
func tryLock(file *os.File) (bool, error) {
	err := setLock(file, syscall.F_WRLCK)
	if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EACCES) {
		return false, nil
	}
	return err == nil, err
}

func unlock(file *os.File) error { return setLock(file, syscall.F_UNLCK) }
