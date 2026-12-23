// Package atomicfile replaces files in one step.
package atomicfile

import (
	"crypto/rand"
	"os"
	"time"
)

const (
	renameTries = 10
	retryDelay  = 50 * time.Millisecond
)

// Write puts data in a new file beside path and renames it over path.
func Write(path string, data []byte, mode os.FileMode) (err error) {
	temporary := path + "." + rand.Text()
	file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(temporary)
		}
	}()
	_, err = file.Write(data)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	// The umask can remove bits from the mode of a new file.
	if err := os.Chmod(temporary, mode); err != nil {
		return err
	}
	return rename(temporary, path)
}

func rename(from, to string) error {
	for try := 1; ; try++ {
		err := os.Rename(from, to)
		if err == nil || try == renameTries || !isBlocked(err) {
			return err
		}
		time.Sleep(retryDelay)
	}
}
