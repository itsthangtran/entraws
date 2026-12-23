package secret

import (
	"context"
	"errors"
	"os/exec"

	"github.com/itsthangtran/entraws/internal/usererr"
)

const maxSecretBytes = 8192

type backend struct {
	program string
}

func newBackend(string) backend { return backend{"secret-tool"} }

func (b backend) secretTool(ctx context.Context, args []string, input string) (result, error) {
	got, err := run(ctx, b.program, args, input)
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return result{}, usererr.New("Install secret-tool first (package libsecret-tools on Debian and Ubuntu).")
	case errors.Is(err, errTimedOut):
		return result{}, usererr.New("The keyring is locked or did not answer. Unlock it, then try again.")
	case ctx.Err() != nil && err != nil:
		return result{}, err
	case err != nil || got.code < 0:
		return result{}, usererr.New("Cannot run %s.", b.program)
	case got.code != 0 && got.stderr != "":
		return result{}, usererr.New("The keyring failed: %s", got.stderr)
	}
	return got, nil
}

func (b backend) get(ctx context.Context, account string) (string, bool, error) {
	got, err := b.secretTool(ctx, []string{"lookup", "service", service, "account", account}, "")
	if err != nil || got.code != 0 {
		return "", false, err
	}
	return got.stdout, true, nil
}

func (b backend) set(ctx context.Context, account, value string) error {
	if len(value) >= maxSecretBytes {
		return usererr.New("The AWS session token is too long for the keyring")
	}
	_, err := b.secretTool(ctx, []string{"store", "--label=" + service, "service", service, "account", account}, value)
	return err
}
