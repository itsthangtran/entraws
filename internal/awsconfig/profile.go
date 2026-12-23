package awsconfig

import (
	"cmp"
	"encoding/json/jsontext"
	"errors"
	"io/fs"
	"math"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/itsthangtran/entraws/internal/usererr"
)

type Profile struct {
	Name     string
	TenantID string
	AppIDURI string
	// RoleARN is empty when the profile names no role.
	RoleARN         string
	DurationSeconds int
	Region          string
}

var (
	safeName       = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@-]*$`)
	tenant         = regexp.MustCompile(`^[A-Za-z0-9.-]+$`)
	role           = regexp.MustCompile(`^arn:aws:iam::\d{12}:role/[\w+=,.@/-]+$`)
	decimal        = regexp.MustCompile(`^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$`)
	prefixed       = regexp.MustCompile(`^0[xXoObB][0-9A-Fa-f]+$`)
	otherPartition = regexp.MustCompile(`^(cn|us-gov)-`)
	regionPattern  = regexp.MustCompile(`^[a-z0-9-]+$`)
)

// HomeDir falls back to the user database when HOME is not set.
func HomeDir() (string, error) {
	if home, err := os.UserHomeDir(); err == nil {
		return home, nil
	}
	current, err := user.Current()
	if err != nil {
		return "", err
	}
	return current.HomeDir, nil
}

func ConfigPath(getenv func(string) string) (string, error) {
	return path(getenv("AWS_CONFIG_FILE"), "config")
}

func CredentialsPath(getenv func(string) string) (string, error) {
	return path(getenv("AWS_SHARED_CREDENTIALS_FILE"), "credentials")
}

func path(configured, name string) (string, error) {
	if configured != "" {
		return configured, nil
	}
	home, err := HomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".aws", name), nil
}

func IsSafeProfileName(name string) bool { return safeName.MatchString(name) }

func readSection(text, header string) (map[string]string, bool) {
	unescape := strings.NewReplacer(`\#`, `#`, `\;`, `;`, `\\`, `\`)
	var section map[string]string
	inside := false
	for line := range strings.Lines(text) {
		parsed, ok := ParseLine(line)
		if !ok {
			continue
		}
		if parsed.IsHeader {
			inside = parsed.Header == header
			if inside && section == nil {
				section = map[string]string{}
			}
			continue
		}
		if !inside || parsed.Key == "azure_default_password" {
			continue
		}
		value := parsed.Value
		if strings.HasPrefix(parsed.Key, "azure_") {
			value = unescape.Replace(value)
		}
		section[parsed.Key] = value
	}
	return section, section != nil
}

// parseHours accepts the numbers that JavaScript accepts. Zero means not a number.
func parseHours(text string) float64 {
	if prefixed.MatchString(text) {
		hours, err := strconv.ParseUint(text, 0, 64)
		if err != nil {
			return 0
		}
		return float64(hours)
	}
	if !decimal.MatchString(text) {
		return 0
	}
	hours, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return 0
	}
	return hours
}

// ReadProfile reads one profile from the AWS config file.
func ReadProfile(name string, getenv func(string) string) (Profile, error) {
	if !IsSafeProfileName(name) {
		// The error only says that name is not UTF-8; the quoted text is still usable.
		quoted, _ := jsontext.AppendQuote(nil, name)
		return Profile{}, usererr.New("Invalid profile name %s. Use letters, digits and _ . @ - only.", quoted)
	}
	file, err := ConfigPath(getenv)
	if err != nil {
		return Profile{}, err
	}
	bytes, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return Profile{}, usererr.New("%s does not exist.", file)
	}
	if err != nil {
		return Profile{}, err
	}
	header := "profile " + name
	if name == "default" {
		header = name
	}
	section, found := readSection(string(bytes), header)
	if !found {
		return Profile{}, usererr.New("Profile %s is not in %s.", name, file)
	}

	profile := Profile{Name: name, TenantID: section["azure_tenant_id"], AppIDURI: section["azure_app_id_uri"]}
	missing := func(key string) error {
		return usererr.New("%s is missing for profile %s in %s.", key, name, file)
	}
	if profile.TenantID == "" {
		return Profile{}, missing("azure_tenant_id")
	}
	if !tenant.MatchString(profile.TenantID) {
		return Profile{}, usererr.New("azure_tenant_id for profile %s must be a UUID or a domain.", name)
	}
	if profile.AppIDURI == "" {
		return Profile{}, missing("azure_app_id_uri")
	}

	profile.RoleARN = section["azure_default_role_arn"]
	if profile.RoleARN != "" && !role.MatchString(profile.RoleARN) {
		return Profile{}, usererr.New("azure_default_role_arn for profile %s must look like arn:aws:iam::<12 digits>:role/<name>.", name)
	}

	hours := parseHours(cmp.Or(section["azure_default_duration_hours"], "1"))
	if hours < 0.25 || hours > 12 {
		return Profile{}, usererr.New("azure_default_duration_hours for profile %s must be a number from 0.25 to 12.", name)
	}
	profile.DurationSeconds = int(math.Round(hours * 3600))

	profile.Region = cmp.Or(section["region"], "us-east-1")
	if otherPartition.MatchString(profile.Region) {
		return Profile{}, usererr.New("GovCloud and China are not supported.")
	}
	if !regionPattern.MatchString(profile.Region) {
		return Profile{}, usererr.New("region for profile %s is not an AWS region.", name)
	}
	return profile, nil
}
