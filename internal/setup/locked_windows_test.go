package setup

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// lockedFile writes a file that nobody can replace until unlock.
func lockedFile(t *testing.T, path, text string) (unlock func()) {
	t.Helper()
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, path, text, 0o600)
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := windows.CloseHandle(reader); err != nil {
			t.Fatal(err)
		}
	}
}
