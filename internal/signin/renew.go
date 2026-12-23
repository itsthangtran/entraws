package signin

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/itsthangtran/entraws/internal/awsconfig"
	"github.com/itsthangtran/entraws/internal/filelock"
	"github.com/itsthangtran/entraws/internal/usererr"
)

// NoFailure is the id to pass to Renew when no failure is known.
const NoFailure = "none"

// Renew signs in for a waiting AWS command, without a window when the saved browser
// session is enough. It reports false after a failure, which it leaves for that
// command to read. A failure with another id than afterFailureID belongs to a sign-in
// that ended while this one waited, so Renew does not try again.
func (d Deps) Renew(ctx context.Context, profile awsconfig.Profile, afterFailureID string) (bool, error) {
	renewed := false
	err := filelock.With(ctx, d.Dir, func() error {
		keys, found, err := readKeys(ctx, d.GetSecret, profile, readTimeout)
		if err != nil {
			return err
		}
		if found && keys.isFresh(profile, time.Now()) {
			renewed = true
			return nil
		}
		last, err := readFailure(d.Dir, profile.Name)
		if err != nil {
			return err
		}
		if last != nil && last.ID != afterFailureID {
			return nil
		}
		response, err := d.captureQuietlyFirst(ctx, profile)
		if err != nil {
			return err
		}
		_, err = d.storeKeys(ctx, profile, response)
		renewed = err == nil
		return err
	})
	if err == nil || errors.Is(err, filelock.ErrTimeout) {
		return renewed, nil
	}
	message := fmt.Sprintf("Sign-in failed. Run: entraws login --profile %s", profile.Name)
	if shown, ok := errors.AsType[*usererr.Error](err); ok {
		message = shown.Error()
	}
	return false, recordFailure(d.Dir, profile.Name, message, isUnanswered(err))
}

func (d Deps) captureQuietlyFirst(ctx context.Context, profile awsconfig.Profile) (string, error) {
	response, err := d.capture(ctx, profile, true)
	if !isUnanswered(err) {
		return response, err
	}
	if d.OverSSH {
		return "", usererr.New("Sign-in needs a browser window. On this computer's own screen, run: entraws login --profile %s", profile.Name)
	}
	return d.capture(ctx, profile, false)
}
