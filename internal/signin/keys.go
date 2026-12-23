// Package signin gets AWS keys through the browser and keeps them fresh.
package signin

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"strconv"
	"strings"
	"time"

	"github.com/itsthangtran/entraws/internal/awsconfig"
	"github.com/itsthangtran/entraws/internal/sts"
)

const (
	minRemaining = 15 * time.Minute
	minUsable    = time.Minute
)

// Keys are the AWS keys of one profile, as entraws stores them.
type Keys struct {
	sts.Credentials
	Fingerprint string
}

// Fingerprint changes with every setting that changes which keys AWS returns.
func Fingerprint(profile awsconfig.Profile) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		profile.TenantID, profile.AppIDURI, profile.RoleARN, strconv.Itoa(profile.DurationSeconds),
	}, "\n")))
	return hex.EncodeToString(sum[:8])
}

func EncodeKeys(keys Keys) string {
	return strings.Join([]string{
		keys.AccessKeyID, keys.SecretAccessKey, keys.SessionToken, keys.Expiration, keys.Fingerprint,
	}, "|")
}

// decodeKeys reports false for a damaged value.
func decodeKeys(value string) (Keys, bool) {
	parts := strings.Split(value, "|")
	if len(parts) < 5 {
		return Keys{}, false
	}
	for _, part := range parts[:5] {
		if part == "" {
			return Keys{}, false
		}
	}
	return Keys{sts.Credentials{
		AccessKeyID: parts[0], SecretAccessKey: parts[1], SessionToken: parts[2], Expiration: parts[3],
	}, parts[4]}, true
}

func (k Keys) lastsLongerThan(needed time.Duration, profile awsconfig.Profile, now time.Time) bool {
	expiration, err := time.Parse(time.RFC3339, k.Expiration)
	return err == nil && k.Fingerprint == Fingerprint(profile) && expiration.Sub(now) > needed
}

// isFresh reports that the keys need no renewal yet.
func (k Keys) isFresh(profile awsconfig.Profile, now time.Time) bool {
	half := time.Duration(profile.DurationSeconds) * time.Second / 2
	return k.lastsLongerThan(min(minRemaining, half), profile, now)
}

// isUsable reports that AWS still accepts the keys.
func (k Keys) isUsable(profile awsconfig.Profile, now time.Time) bool {
	return k.lastsLongerThan(minUsable, profile, now)
}

// processJSON is the answer that AWS tools expect from credential_process.
func (k Keys) processJSON() (string, error) {
	text, err := json.Marshal(struct {
		Version         int
		AccessKeyID     string `json:"AccessKeyId"`
		SecretAccessKey string
		SessionToken    string
		Expiration      string
	}{1, k.AccessKeyID, k.SecretAccessKey, k.SessionToken, k.Expiration})
	return string(text), err
}
