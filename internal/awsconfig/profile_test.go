package awsconfig

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/itsthangtran/entraws/internal/usererr"
)

const tenantID = "00000000-0000-0000-0000-000000000000"

func read(t *testing.T, name, text string) (Profile, error) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return readFrom(name, file)
}

func readFrom(name, file string) (Profile, error) {
	return ReadProfile(name, func(key string) string {
		return map[string]string{"AWS_CONFIG_FILE": file}[key]
	})
}

func stage(lines ...string) string {
	return strings.Join(append([]string{
		"[profile stage]",
		"azure_tenant_id=" + tenantID,
		"azure_app_id_uri=https://example.com/saml",
	}, lines...), "\n")
}

func TestReadsTheDefaultProfileAndFillsInDefaults(t *testing.T) {
	got, err := read(t, "default", "[default]\nazure_tenant_id = example.com\nazure_app_id_uri = https://example.com/saml\\#x\n")
	want := Profile{
		Name:            "default",
		TenantID:        "example.com",
		AppIDURI:        "https://example.com/saml#x",
		DurationSeconds: 3600,
		Region:          "us-east-1",
	}
	if err != nil || got != want {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestReadsANamedProfileAmongOthers(t *testing.T) {
	role := "arn:aws:iam::123456789012:role/team/dev"
	text := "[default]\nregion = eu-west-1\n\n" + stage(
		"# comment = x",
		"; comment = x",
		"  region = nested",
		"azure_default_role_arn = "+role,
		"azure_default_duration_hours=0.5",
		"region=ap-southeast-1",
	) + "\n[profile prod]\nregion = us-west-2\n"
	got, err := read(t, "stage", text)
	want := Profile{
		Name:            "stage",
		TenantID:        tenantID,
		AppIDURI:        "https://example.com/saml",
		RoleARN:         role,
		DurationSeconds: 1800,
		Region:          "ap-southeast-1",
	}
	if err != nil || got != want {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestAcceptsTheDurationText1(t *testing.T) {
	got, err := read(t, "stage", stage("azure_default_duration_hours=1"))
	if err != nil || got.DurationSeconds != 3600 {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestRejectsBadProfiles(t *testing.T) {
	for _, bad := range []struct{ name, text, message string }{
		{"prod", stage(), `Profile prod is not in`},
		{"stage", "[profile stage]\nazure_tenant_id=" + tenantID, `azure_app_id_uri is missing .*config`},
		{"stage", strings.Replace(stage(), tenantID, "example.com/evil", 1), `azure_tenant_id`},
		{"stage", stage("azure_default_role_arn=arn:aws:iam::12:role/x"), `azure_default_role_arn`},
		{"stage", stage("azure_default_duration_hours=13"), `0\.25 to 12`},
		{"stage", stage("azure_default_duration_hours=one"), `0\.25 to 12`},
		{"stage", stage("azure_default_duration_hours=NaN"), `0\.25 to 12`},
		{"stage", stage("region=cn-north-1"), `GovCloud and China`},
		{"stage", stage("region=us-gov-west-1"), `GovCloud and China`},
		{"stage", stage("region=evil.example/"), `not an AWS region`},
		{"x;id", stage(), `Invalid profile name "x;id"`},
		{"my team", stage(), `Invalid profile name`},
	} {
		_, err := read(t, bad.name, bad.text)
		var shown *usererr.Error
		if !errors.As(err, &shown) || !regexp.MustCompile(bad.message).MatchString(shown.Error()) {
			t.Errorf("got %v, want %s", err, bad.message)
		}
	}
}

func TestReportsAMissingConfigFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "none")
	_, err := readFrom("stage", file)
	var shown *usererr.Error
	if !errors.As(err, &shown) || shown.Error() != file+" does not exist." {
		t.Fatalf("got %v", err)
	}
}
