//go:build parity

// Package parity compares the Go code with the TypeScript version.
package parity

import (
	"bufio"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itsthangtran/entraws/internal/awsconfig"
	"github.com/itsthangtran/entraws/internal/saml"
	"github.com/itsthangtran/entraws/internal/signin"
	"github.com/itsthangtran/entraws/internal/sts"
)

const (
	tenant   = "00000000-0000-0000-0000-000000000000"
	provider = "arn:aws:iam::123456789012:saml-provider/entra"
	dev      = "arn:aws:iam::123456789012:role/dev"
	ops      = "arn:aws:iam::123456789012:role/ops"
)

type oracle struct {
	in  io.Writer
	out *bufio.Reader
}

func startOracle(t *testing.T) *oracle {
	t.Helper()
	cmd := exec.Command("node", "--disable-warning=ExperimentalWarning", "oracle.mts")
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = in.Close()
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	})
	return &oracle{in, bufio.NewReader(out)}
}

// ask returns the canonical JSON of the answer, or the error text.
func (o *oracle) ask(t *testing.T, operation string, args ...any) string {
	t.Helper()
	// From Node 24 on, readline also ends a line at U+2028.
	request, err := json.Marshal(map[string]any{"operation": operation, "args": args}, jsontext.EscapeForJS(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.in.Write(append(request, '\n')); err != nil {
		t.Fatal(err)
	}
	line, err := o.out.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var answer struct {
		Value jsontext.Value `json:"value"`
		Error *string        `json:"error"`
	}
	if err := json.Unmarshal(line, &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Error != nil {
		return "error: " + *answer.Error
	}
	return canonical(t, answer.Value)
}

func canonical(t *testing.T, value any) string {
	t.Helper()
	text, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	result := jsontext.Value(text)
	if err := result.Canonicalize(); err != nil {
		t.Fatal(err)
	}
	return string(result)
}

func answer(t *testing.T, value any, err error) string {
	t.Helper()
	if err != nil {
		return "error: " + err.Error()
	}
	return canonical(t, value)
}

func compare(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("Go:         %s\nTypeScript: %s", got, want)
	}
}

type profileJSON struct {
	Name            string `json:"name"`
	TenantID        string `json:"tenantId"`
	AppIDURI        string `json:"appIdUri"`
	RoleARN         string `json:"roleArn,omitempty"`
	DurationSeconds int    `json:"durationSeconds"`
	Region          string `json:"region"`
}

type roleJSON struct {
	RoleARN      string `json:"roleArn"`
	PrincipalARN string `json:"principalArn"`
}

func toRolesJSON(roles []saml.Role) []roleJSON {
	list := make([]roleJSON, len(roles))
	for i, role := range roles {
		list[i] = roleJSON(role)
	}
	return list
}

func stage(lines ...string) string {
	return strings.Join(append([]string{
		"[profile stage]",
		"azure_tenant_id=" + tenant,
		"azure_app_id_uri=https://example.com/saml",
	}, lines...), "\n")
}

func TestProfiles(t *testing.T) {
	node := startOracle(t)
	file := filepath.Join(t.TempDir(), "config")
	for _, c := range []struct{ title, name, text string }{
		{"default", "default", "[default]\nazure_tenant_id = example.com\nazure_app_id_uri = https://example.com/saml\\#x\n"},
		{"among others", "stage", "[default]\nregion = eu-west-1\n\n" + stage("# comment = x", "; comment = x", "  region = nested", "azure_default_role_arn = "+dev, "azure_default_duration_hours=0.5", "region=ap-southeast-1") + "\n[profile prod]\nregion = us-west-2\n"},
		{"duration 1", "stage", stage("azure_default_duration_hours=1")},
		{"missing profile", "prod", stage()},
		{"missing application", "stage", "[profile stage]\nazure_tenant_id=" + tenant},
		{"missing tenant", "stage", "[profile stage]\nazure_app_id_uri=x"},
		{"bad tenant", "stage", strings.Replace(stage(), tenant, "example.com/evil", 1)},
		{"bad role", "stage", stage("azure_default_role_arn=arn:aws:iam::12:role/x")},
		{"duration 13", "stage", stage("azure_default_duration_hours=13")},
		{"duration one", "stage", stage("azure_default_duration_hours=one")},
		{"China", "stage", stage("region=cn-north-1")},
		{"GovCloud", "stage", stage("region=us-gov-west-1")},
		{"bad region", "stage", stage("region=evil.example/")},
		{"bad name", "x;id", stage()},
		{"name with a space", "my team", stage()},
		{"name to quote", "a\"b\\c\n\t<&>\u2028é", stage()},
		{"CRLF", "stage", strings.ReplaceAll(stage("region = eu-west-1", ""), "\n", "\r\n")},
		{"BOM before the header", "stage", "\uFEFF" + stage()},
		{"BOM after a line", "stage", stage("region=eu-west-1\uFEFF")},
		{"tabs", "stage", strings.ReplaceAll(stage("region\t=\teu-west-1\t"), "[profile stage]", "[\tprofile\t\tstage\t]")},
		{"tab before a key", "stage", stage("\tregion=eu-west-1")},
		{"non-breaking spaces", "stage", strings.ReplaceAll(stage("region\u00A0=\u00A0eu-west-1\u00A0"), "[profile stage]", "[profile\u00A0stage]")},
		{"next line character", "stage", stage("region=eu-west-1\u0085")},
		{"only the first run of spaces", "stage", strings.ReplaceAll(stage(), "[profile stage]", "[profile   stage  x]")},
		{"text after the header", "stage", strings.ReplaceAll(stage(), "[profile stage]", "[profile stage] # x ]")},
		{"header without an end", "stage", strings.ReplaceAll(stage(), "[profile stage]", "[profile stage")},
		{"line separator in a header", "stage", strings.ReplaceAll(stage(), "[profile stage]", "[profile\u2028stage]")},
		{"duplicate sections", "stage", stage("region=eu-west-1") + "\n[default]\nregion=x\n[profile stage]\nregion=eu-west-2\n"},
		{"duplicate keys", "stage", stage("region=eu-west-1", "region=eu-west-2")},
		{"empty values", "stage", stage("region=", "azure_default_role_arn =", "azure_default_duration_hours= ")},
		{"empty tenant", "stage", "[profile stage]\nazure_tenant_id=\nazure_app_id_uri=x"},
		{"escapes", "stage", stage(`azure_app_id_uri=a\;b\#c\\\\#d\e`, `region=\#`)},
		{"line without =", "stage", stage("region", "=x")},
		{"number forms", "stage", stage("azure_default_duration_hours=+1.5e0")},
		{"number .5", "stage", stage("azure_default_duration_hours=.5")},
		{"number 1.", "stage", stage("azure_default_duration_hours=1.")},
		{"number 0x2", "stage", stage("azure_default_duration_hours=0x2")},
		{"number 0x1p1", "stage", stage("azure_default_duration_hours=0x1p1")},
		{"number 1_0", "stage", stage("azure_default_duration_hours=1_0")},
		{"number 0b12", "stage", stage("azure_default_duration_hours=0b12")},
		{"number Infinity", "stage", stage("azure_default_duration_hours=Infinity")},
		{"number to round", "stage", stage("azure_default_duration_hours=0.3334")},
	} {
		t.Run(c.title, func(t *testing.T) {
			if err := os.WriteFile(file, []byte(c.text), 0o600); err != nil {
				t.Fatal(err)
			}
			profile, err := awsconfig.ReadProfile(c.name, func(key string) string {
				return map[string]string{"AWS_CONFIG_FILE": file}[key]
			})
			want := node.ask(t, "readProfile", c.name, file)
			compare(t, answer(t, profileJSON(profile), err), want)
			if err == nil {
				compare(t, canonical(t, signin.Fingerprint(profile)), node.ask(t, "fingerprint", profileJSON(profile)))
			}
		})
	}
}

func TestEncodedKeys(t *testing.T) {
	want := startOracle(t).ask(t, "encodeKeys", map[string]string{
		"accessKeyId": "id", "secretAccessKey": "a+b/=", "sessionToken": "tok", "expiration": "2026-01-02T03:04:05.000Z", "fingerprint": "f",
	})
	compare(t, canonical(t, signin.EncodeKeys(signin.Keys{Credentials: sts.Credentials{
		AccessKeyID: "id", SecretAccessKey: "a+b/=", SessionToken: "tok", Expiration: "2026-01-02T03:04:05.000Z",
	}, Fingerprint: "f"})), want)
}

func TestRoles(t *testing.T) {
	node := startOracle(t)
	const attribute = "https://aws.amazon.com/SAML/Attributes/Role"
	for title, xml := range map[string]string{
		"unprefixed":     `<S><Attribute Name="` + attribute + `SessionName"><AttributeValue>me</AttributeValue></Attribute><Attribute Name="` + attribute + `"><AttributeValue>` + dev + `,` + provider + `</AttributeValue><AttributeValue> ` + provider + ` , ` + ops + ` </AttributeValue></Attribute></S>`,
		"prefixed":       `<a:Attribute FriendlyName="Role" Name='` + attribute + `'>` + "\n" + `<a:AttributeValue xsi:type="xs:string">` + dev + `,` + provider + `</a:AttributeValue></a:Attribute>`,
		"no provider":    `<Attribute Name="` + attribute + `"><AttributeValue>` + dev + `</AttributeValue></Attribute>`,
		"no value":       `<Attribute Name="` + attribute + `"></Attribute>`,
		"not a document": `hello`,
	} {
		t.Run(title, func(t *testing.T) {
			encoded := base64.StdEncoding.EncodeToString([]byte(xml))
			compare(t, canonical(t, toRolesJSON(saml.ParseRoles(encoded))), node.ask(t, "parseRoles", encoded))
		})
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(`<Attribute Name="` + attribute + `"><AttributeValue>` + dev + `,` + provider + "</AttributeValue></Attribute><p>\u00ff\u00fe\u00bf?>~</p>"))
	for title, damaged := range map[string]string{
		"URL-safe":               strings.NewReplacer("+", "-", "/", "_").Replace(encoded),
		"stray characters":       encoded[:40] + "!*\r\n \t" + encoded[40:],
		"escaped padding":        strings.TrimRight(encoded, "=") + "%3D",
		"cut":                    encoded[:len(encoded)-3],
		"text after the padding": encoded + "=AAAA",
	} {
		t.Run(title, func(t *testing.T) {
			compare(t, canonical(t, toRolesJSON(saml.ParseRoles(damaged))), node.ask(t, "parseRoles", damaged))
		})
	}
	devRole, opsRole := saml.Role{RoleARN: dev, PrincipalARN: provider}, saml.Role{RoleARN: ops, PrincipalARN: provider}
	for _, c := range []struct {
		title      string
		roles      []saml.Role
		configured string
	}{
		{"choose none", nil, dev},
		{"choose the only one", []saml.Role{devRole}, ""},
		{"choose the configured one", []saml.Role{devRole, opsRole}, ops},
		{"choose one not offered", []saml.Role{devRole}, ops},
		{"choose among several", []saml.Role{devRole, opsRole}, ""},
	} {
		t.Run(c.title, func(t *testing.T) {
			role, err := saml.ChooseRole(c.roles, c.configured)
			compare(t, answer(t, roleJSON(role), err), node.ask(t, "chooseRole", toRolesJSON(c.roles), c.configured))
		})
	}
}
