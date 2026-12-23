package signin

import (
	"crypto/rand"
	"encoding/json/v2"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/itsthangtran/entraws/internal/atomicfile"
)

// failure tells the waiting AWS command why the background sign-in ended.
type failure struct {
	ID string `json:"id"`
	// At is in milliseconds since 1970.
	At      int64  `json:"at"`
	Message string `json:"message"`
	// Cooldown keeps the next AWS commands from opening a window again.
	Cooldown bool `json:"cooldown"`
}

func failurePath(dir, profile string) string {
	return filepath.Join(dir, "failure-"+profile+".json")
}

// readFailure returns nil when the last sign-in did not fail.
func readFailure(dir, profile string) (*failure, error) {
	text, err := os.ReadFile(failurePath(dir, profile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var last failure
	if err := json.Unmarshal(text, &last); err != nil {
		return nil, err
	}
	return &last, nil
}

func recordFailure(dir, profile, message string, cooldown bool) error {
	text, err := json.Marshal(failure{rand.Text(), time.Now().UnixMilli(), message, cooldown})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return atomicfile.Write(failurePath(dir, profile), text, 0o600)
}

func clearFailure(dir, profile string) error {
	err := os.Remove(failurePath(dir, profile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
