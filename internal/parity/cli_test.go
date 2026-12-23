//go:build parity

package parity

import (
	"encoding/json/v2"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const azure = "azure_tenant_id=example.com\nazure_app_id_uri=https://x\n"

// programs returns the command lines of the TypeScript and the Go version.
func programs(t *testing.T) (node, golang []string) {
	t.Helper()
	text, err := os.ReadFile("../../package.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(text, &manifest); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "entraws.exe")
	build := exec.Command("go", "build", "-ldflags", "-X github.com/itsthangtran/entraws/internal/cli.version="+manifest.Version, "-o", binary, "../..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	source, err := filepath.Abs("../../src/cli.ts")
	if err != nil {
		t.Fatal(err)
	}
	return []string{"node", "--disable-warning=ExperimentalWarning", source}, []string{binary}
}

type fixtureHome struct {
	config      string
	credentials string
}

// run returns the exit code, the output and every file, except the text of the launcher.
func (f fixtureHome) run(t *testing.T, program []string, home string, args []string, times int) string {
	t.Helper()
	if err := os.RemoveAll(home); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	config, credentials := filepath.Join(home, "config"), filepath.Join(home, "credentials")
	for path, text := range map[string]string{config: f.config, credentials: f.credentials} {
		if text == "" {
			continue
		}
		if err := os.WriteFile(path, []byte(text), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	var result strings.Builder
	for range times {
		cmd := exec.Command(program[0], append(program[1:len(program):len(program)], args...)...)
		cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "AWS_PROFILE=",
			"AWS_CONFIG_FILE="+config, "AWS_SHARED_CREDENTIALS_FILE="+credentials)
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		_ = cmd.Run()
		if cmd.ProcessState == nil {
			t.Fatalf("%s did not start", program[0])
		}
		fmt.Fprintf(&result, "exit %d\n--- stdout\n%s--- stderr\n%s", cmd.ProcessState.ExitCode(), stdout.String(), stderr.String())
	}
	err := filepath.WalkDir(home, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		text, err := os.ReadFile(path)
		if filepath.Base(filepath.Dir(path)) == "bin" {
			text = nil
		}
		fmt.Fprintf(&result, "--- %s %s\n%q\n", path, info.Mode(), text)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return result.String()
}

func TestSetupLeavesTheSameFiles(t *testing.T) {
	node, golang := programs(t)
	const keys = "aws_access_key_id=ASIAFAKE\naws_secret_access_key=fake\naws_session_token=fake\n"
	crlf := func(text string) string { return strings.ReplaceAll(text, "\n", "\r\n") }
	for title, f := range map[string]fixtureHome{
		"several profiles": {
			"# top\n[default]\n" + azure + "\n[profile stage]\n" + azure + "s3 =\n  max_concurrent_requests = 5\n# note\n\n[profile other]\nregion=x\n[sso-session s]\n" + azure,
			"[stage]\n" + keys + "\n# mine\n[other]\n" + keys + "[default]\naws_access_key_id=AKIAFAKE\n",
		},
		"old entraws lines": {
			"[profile a]\n" + azure + "credential_process = /opt/other --profile a\n[profile b]\ncredential_process=/old/entraws credentials --profile b\n" + azure +
				"[profile c]\ncredential_process\t=\t/home/x/.entraws/bin/entraws credentials --profile old\n" + azure + "[profile d]\n" + azure + "credential_process = node /x/entraws/cli.js credentials --profile d\n",
			"[a]\n" + keys + "[c]\n" + keys,
		},
		"CRLF":                    {crlf("[profile a]\n" + azure + "\n[profile b]\n" + azure), crlf("[a]\n" + keys + "\n[b]\nregion=x\n" + keys)},
		"no final newline":        {"[profile a]\n" + strings.TrimSpace(azure), "[a]\n" + strings.TrimSpace(keys)},
		"CRLF, no final newline":  {"[profile a]\r\n" + strings.TrimSpace(crlf(azure)), ""},
		"mixed line endings":      {"[profile a]\r\nazure_tenant_id=example.com\nazure_app_id_uri=x\r\n\n\n[profile b]\n" + crlf(azure), ""},
		"password":                {"[profile a]\n" + azure + "azure_default_password=hunter2\nregion=x\n", ""},
		"password elsewhere":      {"[profile a]\n" + azure + "[profile z]\nazure_default_password = hunter2", ""},
		"unsafe names":            {"[profile x;id]\n" + azure + "[profile my team]\n" + azure + "[profile é]\n" + azure, "[x;id]\n" + keys},
		"no profile":              {"[default]\nregion=x\n", "[default]\n" + keys},
		"empty values":            {"[profile a]\nazure_tenant_id=\nazure_app_id_uri=x\n[profile b]\n" + azure, "[b]\naws_session_token=\naws_access_key_id=x\n"},
		"duplicate sections":      {"[profile a]\n" + azure + "[profile b]\n" + azure + "[profile a]\n" + azure + "credential_process = /opt/other\n", "[a]\n" + keys + "[a]\nregion=x\n" + keys},
		"comments in credentials": {"[profile a]\n" + azure, "# top\n[a]\n# mine\n" + keys + "aws_expiration=x\naws_security_token=x\n\n  indented = 1\n[b]\n"},
		"blank lines":             {"\n\n[profile a]\n\n" + azure + "\n\n  \n\t\n", "[a]\n" + keys + "\n\n\n"},
		"spaces":                  {"[ profile   a ] # x\nazure_tenant_id = example.com \nazure_app_id_uri\u00a0=\u00a0x\n", "[ a ]\n" + strings.ReplaceAll(keys, "=", " = ")},
		"BOM":                     {"\uFEFF[profile a]\n" + azure + "[profile b]\n" + azure, "\uFEFF[b]\n" + keys},
		"not UTF-8":               {"[profile a]\n" + azure + "# caf\xe9\n", ""},
		"no config":               {"", "[a]\n" + keys},
	} {
		t.Run(title, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "home")
			for _, args := range [][]string{{"setup", "--dry-run"}, {"setup"}} {
				// The second run must find nothing to do.
				compare(t, f.run(t, golang, home, args, 2), f.run(t, node, home, args, 2))
			}
		})
	}
}

func TestCommandLines(t *testing.T) {
	node, golang := programs(t)
	home := filepath.Join(t.TempDir(), "home")
	f := fixtureHome{config: "[profile broken]\nazure_tenant_id=x/y\nazure_app_id_uri=x\n[profile cn]\nregion=cn-north-1\n" + azure}
	for _, line := range []string{
		"",
		"--help",
		"--version",
		"--version login extra",
		"login --help",
		"help",
		"frobnicate",
		"login work",
		"credentials work --profile x",
		"setup a b",
		"credentials -- --profile",
		"credentials",
		"credentials --profile absent",
		"--profile absent credentials",
		"credentials --profile=absent",
		"credentials --profile absent --profile broken",
		"credentials --profile broken",
		"credentials --profile cn",
		"credentials --profile=",
		"credentials --profile x;id",
		"login --profile absent",
		"login --auto --after none --profile absent",
		"--auto login --profile broken",
		"credentials --dry-run --profile absent",
	} {
		t.Run(line, func(t *testing.T) {
			args := strings.Fields(line)
			compare(t, f.run(t, golang, home, args, 1), f.run(t, node, home, args, 1))
		})
	}
	// The texts for unknown options differ. The exit code and the usage do not.
	for _, line := range []string{"--frobnicate", "login -x", "-h", "login --profile", "credentials --profile --"} {
		t.Run(line, func(t *testing.T) {
			short := func(program []string) string {
				got := f.run(t, program, home, strings.Fields(line), 1)
				code, _, _ := strings.Cut(got, "\n")
				_, usage, _ := strings.Cut(got, "\n\nUsage")
				return code + usage
			}
			compare(t, short(golang), short(node))
		})
	}
}
