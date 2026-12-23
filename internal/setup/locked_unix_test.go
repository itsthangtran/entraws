//go:build !windows

package setup

import (
	"os"
	"path/filepath"
	"testing"
)

// lockedFile writes a file that nobody can replace until unlock.
func lockedFile(t *testing.T, path, text string) (unlock func()) {
	t.Helper()
	dir := filepath.Dir(path)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, path, text, 0o600)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
}
