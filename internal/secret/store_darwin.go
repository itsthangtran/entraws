package secret

import (
	"context"
	"errors"
	"fmt"

	"github.com/itsthangtran/entraws/internal/usererr"
)

const (
	// security cuts a longer line without an error.
	maxLineBytes = 4095
	exitLocked   = 36
	exitNotFound = 44
)

// backend runs Apple's own program, so items keep the access rights of earlier versions.
type backend struct {
	program string
}

func newBackend(string) backend { return backend{"/usr/bin/security"} }

func (b backend) security(ctx context.Context, args []string, input string) (result, error) {
	got, err := run(ctx, b.program, args, input)
	switch {
	case errors.Is(err, errTimedOut) || got.code == exitLocked:
		return result{}, usererr.New("The Keychain is locked. Run: security unlock-keychain")
	case ctx.Err() != nil && err != nil:
		return result{}, err
	case err != nil || got.code < 0:
		return result{}, usererr.New("Cannot run %s.", b.program)
	}
	return got, nil
}

func (b backend) get(ctx context.Context, account string) (string, bool, error) {
	got, err := b.security(ctx, []string{"find-generic-password", "-s", service, "-a", account, "-w"}, "")
	if err != nil {
		return "", false, err
	}
	switch got.code {
	case 0:
		return got.stdout, true, nil
	case exitNotFound:
		return "", false, nil
	}
	return "", false, usererr.New("Cannot read the Keychain (security exit %d).", got.code)
}

func (b backend) set(ctx context.Context, account, value string) error {
	line := fmt.Sprintf("add-generic-password -U -s %s -a \"%s\" -w \"%s\"\n", service, account, value)
	if len(line) > maxLineBytes {
		return usererr.New("The AWS session token is too long for the macOS Keychain")
	}
	_, err := b.security(ctx, []string{"-i"}, line)
	return err
}
