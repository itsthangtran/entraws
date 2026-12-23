package signin

import (
	"context"
	"errors"
	"path/filepath"
	"time"
	"uuid"

	"github.com/itsthangtran/entraws/internal/awsconfig"
	"github.com/itsthangtran/entraws/internal/browser"
	"github.com/itsthangtran/entraws/internal/filelock"
	"github.com/itsthangtran/entraws/internal/saml"
	"github.com/itsthangtran/entraws/internal/sts"
)

const (
	windowTimeout   = 5 * time.Minute
	headlessTimeout = 10 * time.Second
)

// Deps is what a sign-in needs from the outside.
type Deps struct {
	// Dir holds the lock, the last failures and the browser profile.
	Dir string
	// OverSSH means that a window would open on a screen that the user does not see.
	OverSSH     bool
	CaptureSAML func(context.Context, browser.Options) (string, error)
	AssumeRole  func(context.Context, awsconfig.Profile, saml.Role, string) (sts.Credentials, error)
	GetSecret   func(ctx context.Context, account string) (string, bool, error)
	SetSecret   func(ctx context.Context, account, value string) error
}

type SignedIn struct {
	RoleARN    string
	Expiration string
}

func (d Deps) capture(ctx context.Context, profile awsconfig.Profile, headless bool) (string, error) {
	id := uuid.NewV4().String()
	address, err := saml.LoginURL(profile.TenantID, profile.AppIDURI, id, time.Now())
	if err != nil {
		return "", err
	}
	timeout := windowTimeout
	if headless {
		timeout = headlessTimeout
	}
	return d.CaptureSAML(ctx, browser.Options{
		URL:         address,
		RequestID:   id,
		Timeout:     timeout,
		Headless:    headless,
		UserDataDir: filepath.Join(d.Dir, "chrome"),
	})
}

func (d Deps) storeKeys(ctx context.Context, profile awsconfig.Profile, response string) (SignedIn, error) {
	role, err := saml.ChooseRole(saml.ParseRoles(response), profile.RoleARN)
	if err != nil {
		return SignedIn{}, err
	}
	keys, err := d.AssumeRole(ctx, profile, role, response)
	if err != nil {
		return SignedIn{}, err
	}
	if ctx.Err() != nil {
		return SignedIn{}, context.Cause(ctx)
	}
	if err := d.SetSecret(ctx, profile.Name, EncodeKeys(Keys{keys, Fingerprint(profile)})); err != nil {
		return SignedIn{}, err
	}
	return SignedIn{role.RoleARN, keys.Expiration}, clearFailure(d.Dir, profile.Name)
}

// isUnanswered reports that the user closed the window or did not finish in time.
func isUnanswered(err error) bool {
	return errors.Is(err, browser.ErrCancelled) || errors.Is(err, browser.ErrTimeout)
}

// SignIn always opens a window.
func (d Deps) SignIn(ctx context.Context, profile awsconfig.Profile) (SignedIn, error) {
	var signedIn SignedIn
	err := filelock.With(ctx, d.Dir, func() error {
		response, err := d.capture(ctx, profile, false)
		if err == nil {
			signedIn, err = d.storeKeys(ctx, profile, response)
		}
		if isUnanswered(err) {
			// Stops a waiting worker from opening a second window.
			return errors.Join(err, recordFailure(d.Dir, profile.Name, err.Error(), true))
		}
		return err
	})
	return signedIn, err
}
