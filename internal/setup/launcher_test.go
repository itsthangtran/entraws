package setup

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const programVariable = "ENTRAWS_TEST_PROGRAM"

// A copy of the test binary stands in for entraws and prints its arguments.
func TestMain(m *testing.M) {
	switch os.Getenv(programVariable) {
	case "arguments":
		text, err := json.Marshal(os.Args[1:])
		if err != nil {
			panic(err)
		}
		fmt.Println(string(text))
		os.Exit(7)
	case "installed":
		fmt.Println(InstalledPath())
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func copyProgram(t *testing.T, path string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = source.Close() }()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	target, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(target, source); err != nil {
		t.Fatal(err)
	}
	if err := target.Close(); err != nil {
		t.Fatal(err)
	}
}

type launched struct {
	code           int
	stdout, stderr string
}

func launch(t *testing.T, launcher, path string) launched {
	t.Helper()
	cmd := exec.Command(launcher, "a b", "c")
	cmd.Env = append(os.Environ(), programVariable+"=arguments", "PATH="+path)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	_ = cmd.Run()
	if cmd.ProcessState == nil {
		t.Fatal("the launcher did not start")
	}
	return launched{cmd.ProcessState.ExitCode(), strings.TrimSpace(stdout.String()), strings.TrimSpace(stderr.String())}
}

func newLauncher(t *testing.T, binaryPath string) string {
	t.Helper()
	home := t.TempDir()
	if err := writeLauncher(home, binaryPath); err != nil {
		t.Fatal(err)
	}
	expectMode(t, launcherPath(home), 0o755)
	return launcherPath(home)
}

func expectStarted(t *testing.T, got launched) {
	t.Helper()
	if want := (launched{7, `["a b","c"]`, ""}); got != want {
		t.Fatalf("got %+v", got)
	}
}

func expectMissing(t *testing.T, got launched) {
	t.Helper()
	if want := (launched{1, "", "entraws: not found. Install it again, then run entraws setup"}); got != want {
		t.Fatalf("got %+v", got)
	}
}

func TestLauncherSurvivesAMovedProgramAndReportsARemovedOne(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "it's 100% here")
	program := filepath.Join(folder, exe("entraws"))
	copyProgram(t, program)
	expectStarted(t, launch(t, newLauncher(t, program), "/nowhere"))

	moved := newLauncher(t, filepath.Join(t.TempDir(), "gone", exe("entraws")))
	expectStarted(t, launch(t, moved, folder))
	expectMissing(t, launch(t, moved, "/nowhere"))
}

func TestLauncherNeverStartsItself(t *testing.T) {
	launcher := newLauncher(t, filepath.Join(t.TempDir(), "gone", exe("entraws")))
	own := filepath.Dir(launcher)
	expectMissing(t, launch(t, launcher, own))
	folder := t.TempDir()
	copyProgram(t, filepath.Join(folder, exe("entraws")))
	expectStarted(t, launch(t, launcher, own+string(filepath.ListSeparator)+folder))
}

func TestLauncherKeepsWorkingAfterALinkMovesToANewVersion(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(root, "bin", exe("entraws"))
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	version := func(name string) string { return filepath.Join(root, "Cellar", name, exe("entraws")) }
	copyProgram(t, version("1.2.0"))
	if err := os.Symlink(version("1.2.0"), link); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(link)
	cmd.Env = append(os.Environ(), programVariable+"=installed", "PATH="+filepath.Dir(link))
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	expect(t, strings.TrimSpace(string(out)), link+" <nil>")

	launcher := newLauncher(t, link)
	expectStarted(t, launch(t, launcher, "/nowhere"))
	copyProgram(t, version("1.3.0"))
	for _, step := range []error{os.Remove(link), os.Symlink(version("1.3.0"), link), os.RemoveAll(filepath.Dir(version("1.2.0")))} {
		if step != nil {
			t.Fatal(step)
		}
	}
	expectStarted(t, launch(t, launcher, "/nowhere"))
}

func TestInstalledPathIgnoresAnotherProgramInPath(t *testing.T) {
	folder, other := t.TempDir(), t.TempDir()
	program := filepath.Join(folder, exe("entraws"))
	copyProgram(t, program)
	copyProgram(t, filepath.Join(other, exe("entraws")))
	cmd := exec.Command(program)
	cmd.Env = append(os.Environ(), programVariable+"=installed", "PATH="+other)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	got, _, _ := strings.Cut(strings.TrimSpace(string(out)), " <nil>")
	gotInfo, err := os.Stat(got)
	if err != nil {
		t.Fatal(err)
	}
	wantInfo, err := os.Stat(program)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(gotInfo, wantInfo) {
		t.Fatalf("got %s", got)
	}
}
