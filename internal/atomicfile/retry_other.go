//go:build !windows

package atomicfile

func isBlocked(error) bool { return false }
