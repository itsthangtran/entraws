// Package secret keeps the AWS keys in the encrypted store of the system.
package secret

import (
	"context"
	"regexp"
	"time"

	"github.com/itsthangtran/entraws/internal/usererr"
)

const (
	service        = "entraws"
	defaultTimeout = 60 * time.Second
)

var allowed = regexp.MustCompile(`^[A-Za-z0-9+/=:._|-]+$`)

// Store is the Keychain on macOS, the Secret Service on Linux and DPAPI on Windows.
type Store struct {
	backend backend
}

// New returns the store of this system. Only Windows keeps encrypted files in dir.
func New(dir string) *Store {
	return &Store{newBackend(dir)}
}

func withDefaultTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, defaultTimeout)
}

// Get reports false when the store has no value for account.
func (s *Store) Get(ctx context.Context, account string) (string, bool, error) {
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()
	return s.backend.get(ctx, account)
}

// Set saves value and reads it back.
func (s *Store) Set(ctx context.Context, account, value string) error {
	if !allowed.MatchString(value) {
		return usererr.New("The AWS keys contain an unexpected character.")
	}
	ctx, cancel := withDefaultTimeout(ctx)
	defer cancel()
	if err := s.backend.set(ctx, account, value); err != nil {
		return err
	}
	saved, _, err := s.backend.get(ctx, account)
	if err != nil {
		return err
	}
	if saved != value {
		return usererr.New("Cannot save the AWS keys.")
	}
	return nil
}
