package signin

import (
	"testing"
	"time"

	"github.com/itsthangtran/entraws/internal/awsconfig"
	"github.com/itsthangtran/entraws/internal/sts"
)

const roleARN = "arn:aws:iam::123456789012:role/dev"

func testProfile() awsconfig.Profile {
	return awsconfig.Profile{
		Name:            "stage",
		TenantID:        "00000000-0000-0000-0000-000000000000",
		AppIDURI:        "https://example.com/saml",
		RoleARN:         roleARN,
		DurationSeconds: 3600,
		Region:          "us-east-1",
	}
}

func expiresIn(d time.Duration) string {
	return time.Now().Add(d).UTC().Format("2006-01-02T15:04:05.000Z")
}

func testKeys(expiration string, profile awsconfig.Profile) Keys {
	return Keys{sts.Credentials{AccessKeyID: "ASIAEXAMPLE", SecretAccessKey: "secret", SessionToken: "token", Expiration: expiration}, Fingerprint(profile)}
}

// The values come from entraws 1.1.0. Another value would discard every stored key.
func TestFingerprintMatchesEarlierVersions(t *testing.T) {
	profile := testProfile()
	profile.RoleARN = ""
	if got := Fingerprint(profile); got != "e69b9bbd746b7b4d" {
		t.Errorf("without a role: %s", got)
	}
	profile.RoleARN, profile.DurationSeconds = roleARN, 1800
	if got := Fingerprint(profile); got != "b4cf3a120e029d67" {
		t.Errorf("with a role: %s", got)
	}
}

func TestKeysKeepTheStoredFormat(t *testing.T) {
	const stored = "ASIAEXAMPLE|a+b/c=|tok|2026-01-02T03:04:05.000Z|e69b9bbd746b7b4d"
	keys, ok := decodeKeys(stored)
	want := Keys{sts.Credentials{AccessKeyID: "ASIAEXAMPLE", SecretAccessKey: "a+b/c=", SessionToken: "tok", Expiration: "2026-01-02T03:04:05.000Z"}, "e69b9bbd746b7b4d"}
	if !ok || keys != want {
		t.Fatalf("got %+v", keys)
	}
	if got := EncodeKeys(keys); got != stored {
		t.Fatalf("got %s", got)
	}
	for _, damaged := range []string{"", "damaged", "a|b|c|d", "a||c|d|e"} {
		if _, ok := decodeKeys(damaged); ok {
			t.Errorf("%q was accepted", damaged)
		}
	}
}

func TestKeysPrintInTheOrderOfEarlierVersions(t *testing.T) {
	got, err := Keys{sts.Credentials{AccessKeyID: "id", SecretAccessKey: "a<b>&c", SessionToken: "tok", Expiration: "2026-01-02T03:04:05.000Z"}, "x"}.processJSON()
	want := `{"Version":1,"AccessKeyId":"id","SecretAccessKey":"a<b>&c","SessionToken":"tok","Expiration":"2026-01-02T03:04:05.000Z"}`
	if err != nil || got != want {
		t.Fatalf("got %s, %v", got, err)
	}
}

func TestJudgesFreshnessByTimeLeftAndFingerprint(t *testing.T) {
	profile, short, other := testProfile(), testProfile(), testProfile()
	short.DurationSeconds = 900
	other.RoleARN += "-other"
	for _, c := range []struct {
		minutes int
		of, by  awsconfig.Profile
		want    bool
	}{
		{14, short, short, true},
		{7, short, short, false},
		{16, profile, profile, true},
		{14, profile, profile, false},
		{60, profile, other, false},
	} {
		keys := testKeys(expiresIn(time.Duration(c.minutes)*time.Minute), c.of)
		if got := keys.isFresh(c.by, time.Now()); got != c.want {
			t.Errorf("%d minutes: got %t", c.minutes, got)
		}
	}
	if testKeys("soon", profile).isFresh(profile, time.Now()) {
		t.Error("keys without a valid expiration are fresh")
	}
}

func TestKeysAreUsableUntilTheLastMinute(t *testing.T) {
	profile, other := testProfile(), testProfile()
	other.RoleARN += "-other"
	keys := testKeys(expiresIn(2*time.Minute), profile)
	if !keys.isUsable(profile, time.Now()) {
		t.Error("keys with two minutes left are not usable")
	}
	if keys.isUsable(profile, time.Now().Add(90*time.Second)) || keys.isUsable(other, time.Now()) {
		t.Error("ending keys or keys of another role are usable")
	}
}
