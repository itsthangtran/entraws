package signin

import (
	"context"
	"time"

	"github.com/itsthangtran/entraws/internal/awsconfig"
	"github.com/itsthangtran/entraws/internal/usererr"
)

const (
	// Some AWS tools stop waiting after a minute.
	commandLimit = 50 * time.Second
	pollInterval = 500 * time.Millisecond
	// A locked store must be reported early, but a slow one needs time to answer.
	readTimeout    = 10 * time.Second
	minReadTimeout = time.Second
	cooldown       = 10 * time.Minute
)

type getSecret = func(ctx context.Context, account string) (string, bool, error)

// CommandDeps is what an AWS command that waits for keys needs from the outside.
type CommandDeps struct {
	Dir       string
	GetSecret getSecret
	// StartWorker runs Renew in a process that outlives this one.
	StartWorker func(afterFailureID string) error
}

func readKeys(ctx context.Context, get getSecret, profile awsconfig.Profile, timeout time.Duration) (Keys, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	value, found, err := get(ctx, profile.Name)
	if err != nil || !found {
		return Keys{}, false, err
	}
	keys, ok := decodeKeys(value)
	return keys, ok, nil
}

// Credentials returns the JSON for credential_process, after a renewal when needed.
func (d CommandDeps) Credentials(ctx context.Context, profile awsconfig.Profile) (string, error) {
	deadline := time.Now().Add(commandLimit)
	stored, found, err := readKeys(ctx, d.GetSecret, profile, readTimeout)
	if err != nil {
		return "", err
	}
	if found && stored.isFresh(profile, time.Now()) {
		return stored.processJSON()
	}
	renewed, err := d.renewedKeys(ctx, profile, deadline)
	if err == nil {
		return renewed.processJSON()
	}
	if found && stored.isUsable(profile, time.Now()) {
		return stored.processJSON()
	}
	return "", err
}

func (d CommandDeps) renewedKeys(ctx context.Context, profile awsconfig.Profile, deadline time.Time) (Keys, error) {
	before, err := readFailure(d.Dir, profile.Name)
	if err != nil {
		return Keys{}, err
	}
	beforeID := NoFailure
	if before != nil {
		beforeID = before.ID
		// A clock that was set back must not pause sign-in for longer.
		age := time.Since(time.UnixMilli(before.At))
		if before.Cooldown && age >= 0 && age < cooldown {
			return Keys{}, usererr.New("%s\nRun: entraws login --profile %s", before.Message, profile.Name)
		}
	}
	if err := d.StartWorker(beforeID); err != nil {
		return Keys{}, err
	}
	for time.Until(deadline) > pollInterval+minReadTimeout {
		select {
		case <-ctx.Done():
			return Keys{}, context.Cause(ctx)
		case <-time.After(pollInterval):
		}
		timeout := max(minReadTimeout, min(readTimeout, time.Until(deadline)))
		keys, found, err := readKeys(ctx, d.GetSecret, profile, timeout)
		if err != nil {
			return Keys{}, err
		}
		if found && keys.isFresh(profile, time.Now()) {
			return keys, nil
		}
		last, err := readFailure(d.Dir, profile.Name)
		if err != nil {
			return Keys{}, err
		}
		if last != nil && last.ID != beforeID {
			return Keys{}, usererr.New("%s", last.Message)
		}
	}
	return Keys{}, usererr.New("Finish signing in in the browser window, then run your command again.")
}
