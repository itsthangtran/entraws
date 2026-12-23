package atomicfile

import (
	"errors"
	"syscall"
)

const (
	sharingViolation syscall.Errno = 32
	lockViolation    syscall.Errno = 33
)

// isBlocked reports that a reader or a virus scanner holds the target for a moment.
func isBlocked(err error) bool {
	var code syscall.Errno
	if !errors.As(err, &code) {
		return false
	}
	return code == syscall.ERROR_ACCESS_DENIED || code == sharingViolation || code == lockViolation
}
