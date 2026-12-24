package setup

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/itsthangtran/entraws/internal/usererr"
)

const (
	azure     = "azure_tenant_id=example.com\nazure_app_id_uri=https://x\n"
	temporary = "aws_access_key_id=ASIAFAKE\naws_secret_access_key=fake\naws_session_token=fake\n"
	longLived = "aws_access_key_id=AKIAFAKE\naws_secret_access_key=fake\n"
)

type fixture struct {
	t *testing.T
	Options
}

func write(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func readText(t *testing.T, path string) string {
	t.Helper()
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func expect(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func expectMatch(t *testing.T, text, pattern string, want bool) {
	t.Helper()
	if regexp.MustCompile("(?m)"+pattern).MatchString(text) != want {
		t.Fatalf("matching %s is not %t:\n%s", pattern, want, text)
	}
}

func expectMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != want {
		t.Fatalf("%s has mode %o, want %o", path, info.Mode().Perm(), want)
	}
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var list []string
	for _, entry := range entries {
		list = append(list, entry.Name())
	}
	return list
}

// prepare writes the credentials file only when credentials is not empty.
func prepare(t *testing.T, config, credentials string) *fixture {
	t.Helper()
	home := t.TempDir()
	f := &fixture{t, Options{
		Home:            home,
		BinaryPath:      filepath.Join(home, "entraws-program"),
		ConfigFile:      filepath.Join(home, "config"),
		CredentialsFile: filepath.Join(home, "credentials"),
	}}
	write(t, f.ConfigFile, config, 0o640)
	if credentials != "" {
		write(t, f.CredentialsFile, credentials, 0o600)
	}
	return f
}

func (f *fixture) run() string {
	f.t.Helper()
	report, err := Run(f.Options)
	if err != nil {
		f.t.Fatal(err)
	}
	return strings.Join(report, "\n")
}

func (f *fixture) config() string { f.t.Helper(); return readText(f.t, f.ConfigFile) }

func (f *fixture) credentials() string { f.t.Helper(); return readText(f.t, f.CredentialsFile) }

func (f *fixture) line(name string) string {
	return "credential_process = " + launcherPath(f.Home) + " credentials --profile " + name
}

func TestMigratesProfilesOnceAndKeepsEverythingElse(t *testing.T) {
	nested := "s3 =\n  max_concurrent_requests = 5\n"
	f := prepare(t,
		"# top\n[default]\n"+azure+"\n[profile stage]\n"+azure+nested+"# note about prod\n\n[profile other]\nregion=x\n[sso-session s]\n"+azure,
		"[stage]\n"+temporary+"\n# mine\n[other]\n"+temporary+"[default]\n"+longLived)
	original := f.config()
	report := f.run()
	migrated := "# top\n[default]\n" + azure + f.line("default") + "\n\n[profile stage]\n" + azure + nested + f.line("stage") + "\n# note about prod\n\n[profile other]\nregion=x\n[sso-session s]\n" + azure
	expect(t, f.config(), migrated)
	expect(t, f.credentials(), "# mine\n[other]\n"+temporary+"[default]\n"+longLived)
	expectMatch(t, report, `^stage: now uses entraws; removed its temporary keys`, true)
	expectMatch(t, report, `default still uses the keys in .*they win over`, true)
	expectMatch(t, report, `FAKE|fake`, false)
	expectMode(t, f.ConfigFile, 0o640)

	backup := f.ConfigFile + ".before-entraws"
	if !strings.Contains(report, backup) {
		t.Fatal(report)
	}
	expect(t, readText(t, backup), original)
	expectMode(t, backup, 0o600)

	again := f.run()
	expectMatch(t, again, `^stage: already uses entraws$`, true)
	expectMatch(t, again, `Backup`, false)
	expect(t, f.config(), migrated)
	if got := names(t, f.Home); !slices.Equal(got, []string{".entraws", "config", "config.before-entraws", "credentials"}) {
		t.Fatalf("got %v", got)
	}
}

func TestUpdatesAnOldEntrawsLineAndLeavesOtherProcessesAlone(t *testing.T) {
	other := "credential_process = /opt/other --profile a\n"
	f := prepare(t,
		"[profile a]\n"+azure+other+"[profile b]\ncredential_process=/old/entraws credentials --profile b\n"+azure,
		"[a]\n"+temporary)
	report := f.run()
	expect(t, f.config(), "[profile a]\n"+azure+other+"[profile b]\n"+f.line("b")+"\n"+azure)
	expect(t, f.credentials(), "[a]\n"+temporary)
	expectMatch(t, report, `^a: left alone`, true)
}

func TestKeepsCRLFAndAMissingFinalNewline(t *testing.T) {
	crlf := strings.ReplaceAll(azure, "\n", "\r\n")
	windows := prepare(t, "[profile a]\r\n"+crlf+"\r\n[profile b]\r\n"+crlf, "")
	windows.run()
	expect(t, windows.config(), "[profile a]\r\n"+crlf+windows.line("a")+"\r\n\r\n[profile b]\r\n"+crlf+windows.line("b")+"\r\n")

	open := prepare(t, "[profile a]\n"+strings.TrimSuffix(azure, "\n"), "")
	open.run()
	expect(t, open.config(), "[profile a]\n"+azure+open.line("a"))

	openCRLF := prepare(t, "[profile a]\r\n"+strings.TrimSuffix(crlf, "\r\n"), "")
	openCRLF.run()
	expect(t, openCRLF.config(), "[profile a]\r\n"+crlf+openCRLF.line("a"))
}

func TestRemovesOnlyTheTemporaryKeysFromASectionWithOtherSettings(t *testing.T) {
	f := prepare(t, "[profile a]\n"+azure,
		"[a]\n# old: aws_access_key_id=AKIAFAKE\nregion=eu-west-1\n"+temporary+"aws_expiration=2026-01-01T00:00:00.000Z\n")
	f.run()
	expect(t, f.credentials(), "[a]\n# old: aws_access_key_id=AKIAFAKE\nregion=eu-west-1\n")
}

func TestLeavesASavedPasswordOutOfTheBackup(t *testing.T) {
	for _, line := range []string{"azure_default_password=hunter2\n", "  azure_default_password = hunter2\r\n"} {
		f := prepare(t, "[profile a]\n"+azure+line, "")
		expectMatch(t, f.run(), `azure_default_password`, true)
		expect(t, readText(t, f.ConfigFile+".before-entraws"), "[profile a]\n"+azure)
	}
}

func TestSkipsUnsafeNamesAndWarnsAboutASavedPassword(t *testing.T) {
	text := "[profile x;id]\n" + azure + "azure_default_password=hunter2\n"
	f := prepare(t, text, "")
	report := f.run()
	expect(t, f.config(), text)
	expectMatch(t, report, `^x;id: skipped`, true)
	expectMatch(t, report, `azure_default_password`, true)
	expectMatch(t, report, `hunter2`, false)
}

func TestADryRunWritesNothing(t *testing.T) {
	f := prepare(t, "[profile a]\n"+azure, "[a]\n"+temporary)
	f.DryRun = true
	expectMatch(t, f.run(), `^a: would use entraws; would remove`, true)
	expect(t, f.config(), "[profile a]\n"+azure)
	expect(t, f.credentials(), "[a]\n"+temporary)
	if got := names(t, f.Home); !slices.Equal(got, []string{"config", "credentials"}) {
		t.Fatalf("got %v", got)
	}
}

func TestKeepsTheFirstBackup(t *testing.T) {
	f := prepare(t, "[profile a]\n"+azure, "")
	first := f.config()
	f.run()
	write(t, f.ConfigFile, f.config()+"[profile b]\n"+azure, 0o640)
	expectMatch(t, f.run(), `^Earlier backup kept: `, true)
	expect(t, readText(t, f.ConfigFile+".before-entraws"), first)
}

func TestARerunFinishesAfterTheCredentialsFileCouldNotBeWritten(t *testing.T) {
	f := prepare(t, "[profile a]\n"+azure, "[a]\n"+temporary)
	f.CredentialsFile = filepath.Join(f.Home, "locked", "credentials")
	unlock := lockedFile(t, f.CredentialsFile, "[a]\n"+temporary)
	_, err := Run(f.Options)
	if shown, ok := errors.AsType[*usererr.Error](err); !ok || !strings.Contains(shown.Error(), "setup again") {
		t.Fatalf("got %v", err)
	}
	unlock()
	if got := names(t, filepath.Dir(f.CredentialsFile)); !slices.Equal(got, []string{"credentials"}) {
		t.Fatalf("got %v", got)
	}
	f.run()
	expect(t, f.credentials(), "")
}

func TestWritesThroughASymlinkedConfig(t *testing.T) {
	f := prepare(t, "[profile a]\n"+azure, "")
	target := f.ConfigFile
	f.ConfigFile = filepath.Join(f.Home, "link")
	if err := os.Symlink(target, f.ConfigFile); err != nil {
		t.Fatal(err)
	}
	f.run()
	if info, err := os.Lstat(f.ConfigFile); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the link is gone: %v", err)
	}
	if !strings.Contains(readText(t, target), f.line("a")) {
		t.Fatal(readText(t, target))
	}
}

func TestRefusesNpxAndAHomePathThatAWSToolsCannotRun(t *testing.T) {
	for _, change := range []func(*Options){
		func(o *Options) { o.BinaryPath = "/x/_npx/1/bin/entraws" },
		func(o *Options) { o.Home = "/Users/my name" },
		func(o *Options) { o.Home = "/Users/my\u00a0name" },
		func(o *Options) { o.Home = "/Users/o'neil" },
	} {
		f := prepare(t, "[profile a]\n"+azure, "")
		change(&f.Options)
		_, err := Run(f.Options)
		if _, ok := errors.AsType[*usererr.Error](err); !ok {
			t.Errorf("%s, %s: got %v", f.Home, f.BinaryPath, err)
		}
	}
}

func TestRefusesAFileThatIsNotUTF8(t *testing.T) {
	text := "[profile a]\n" + azure + "# caf\xe9\n"
	f := prepare(t, text, "")
	if _, err := Run(f.Options); err == nil || !strings.HasSuffix(err.Error(), "is not UTF-8 text.") {
		t.Fatalf("got %v", err)
	}
	expect(t, f.config(), text)
}

func TestAHomePathWithASpaceWorksOnlyThroughAShortWindowsName(t *testing.T) {
	f := prepare(t, "[profile a]\n"+azure, "")
	f.Home = filepath.Join(f.Home, "entraws set up")
	if err := os.Mkdir(f.Home, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := Run(f.Options)
	if runtime.GOOS != "windows" {
		if _, ok := errors.AsType[*usererr.Error](err); !ok {
			t.Fatalf("got %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	command := regexp.MustCompile(`(?m)^credential_process = (\S+) credentials --profile a$`).FindStringSubmatch(f.config())
	if command == nil {
		t.Fatal(f.config())
	}
	for _, path := range []string{command[1], launcherPath(f.Home)} {
		if _, err := os.Stat(path); err != nil {
			t.Error(err)
		}
	}
}
