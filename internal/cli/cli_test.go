package cli

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/itsthangtran/entraws/internal/filelock"
)

const roleVariable = "ENTRAWS_TEST_ROLE"

// The test binary run again is entraws, an AWS command that starts a worker, or that worker.
func TestMain(m *testing.M) {
	switch os.Getenv(roleVariable) {
	case "":
		os.Exit(m.Run())
	case "entraws":
		os.Exit(Run(os.Args[1:], os.Stdout, os.Stderr))
	case "starter":
		if err := os.Setenv(roleVariable, "worker"); err != nil {
			panic(err)
		}
		if err := startWorker("stage", "none"); err != nil {
			panic(err)
		}
		fmt.Println("started")
		// Stays in the process group until the test has sent its signal.
		time.Sleep(500 * time.Millisecond)
	case "worker":
		text := fmt.Sprintln(os.Getpid(), strings.Join(os.Args[1:], " "))
		if err := os.WriteFile(os.Getenv("ENTRAWS_TEST_FILE"), []byte(text), 0o600); err != nil {
			panic(err)
		}
		time.Sleep(10 * time.Second)
	}
}

type home struct {
	dir         string
	config      string
	credentials string
}

func newHome(t *testing.T) home {
	t.Helper()
	dir := t.TempDir()
	h := home{dir, filepath.Join(dir, "my-config"), filepath.Join(dir, "my-credentials")}
	h.write(t, h.config, "")
	return h
}

func (h home) write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (h home) command(args ...string) *exec.Cmd {
	self, err := os.Executable()
	if err != nil {
		panic(err)
	}
	cmd := exec.Command(self, args...)
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(entry string) bool { return strings.HasPrefix(entry, "AWS_PROFILE=") }),
		roleVariable+"=entraws",
		"HOME="+h.dir,
		"USERPROFILE="+h.dir,
		"AWS_CONFIG_FILE="+h.config,
		"AWS_SHARED_CREDENTIALS_FILE="+h.credentials,
	)
	return cmd
}

type ended struct {
	code           int
	stdout, stderr string
}

func finish(t *testing.T, cmd *exec.Cmd) ended {
	t.Helper()
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	_ = cmd.Run()
	if cmd.ProcessState == nil {
		t.Fatal("entraws did not start")
	}
	return ended{cmd.ProcessState.ExitCode(), stdout.String(), stderr.String()}
}

func expectEnd(t *testing.T, got, want ended) {
	t.Helper()
	if got != want {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func TestPrintsUsageForHelpAndForNoCommand(t *testing.T) {
	h := newHome(t)
	for _, args := range [][]string{{"--help"}, {}, {"login", "--help"}} {
		expectEnd(t, finish(t, h.command(args...)), ended{0, usage, ""})
	}
}

func TestPrintsTheVersion(t *testing.T) {
	got := finish(t, newHome(t).command("--version"))
	if got.code != 0 || got.stderr != "" || !regexp.MustCompile(`^\S+\n$`).MatchString(got.stdout) {
		t.Fatalf("got %+v", got)
	}
}

func TestRejectsAnUnknownCommandOrOptionWithUsage(t *testing.T) {
	h := newHome(t)
	for _, arg := range []string{"frobnicate", "--frobnicate"} {
		got := finish(t, h.command(arg))
		if got.code != 2 || got.stdout != "" || !strings.Contains(got.stderr, "frobnicate") || !strings.HasSuffix(got.stderr, "\n\n"+usage) {
			t.Fatalf("got %+v", got)
		}
	}
	if got := finish(t, h.command("login", "--profile")); got.code != 2 {
		t.Fatalf("got %+v", got)
	}
}

func TestRejectsAnArgumentAfterTheCommand(t *testing.T) {
	h := newHome(t)
	want := ended{2, "", "Unexpected argument: work\n\n" + usage}
	for _, command := range []string{"login", "credentials", "setup"} {
		expectEnd(t, finish(t, h.command(command, "work")), want)
		expectEnd(t, finish(t, h.command(command, "--", "work")), want)
	}
}

func (h home) missing(name string) ended {
	return ended{1, "", "Profile " + name + " is not in " + h.config + ".\n"}
}

func TestReportsAMissingProfileInOneLine(t *testing.T) {
	h := newHome(t)
	expectEnd(t, finish(t, h.command("credentials", "--profile", "absent")), h.missing("absent"))
	expectEnd(t, finish(t, h.command("--profile=absent", "credentials")), h.missing("absent"))
}

func TestAcceptsTheOptionsOfTheBackgroundWorker(t *testing.T) {
	h := newHome(t)
	expectEnd(t, finish(t, h.command("login", "--auto", "--after", "none", "--profile", "absent")), h.missing("absent"))
}

func TestTakesTheProfileFromTheOptionThenAWSProfileThenDefault(t *testing.T) {
	h := newHome(t)
	fromEnvironment := func(args ...string) *exec.Cmd {
		cmd := h.command(args...)
		cmd.Env = append(cmd.Env, "AWS_PROFILE=from-env")
		return cmd
	}
	expectEnd(t, finish(t, h.command("credentials")), h.missing("default"))
	expectEnd(t, finish(t, fromEnvironment("credentials")), h.missing("from-env"))
	expectEnd(t, finish(t, fromEnvironment("credentials", "--profile", "from-option")), h.missing("from-option"))
}

func TestPrintsAnUnexpectedErrorInOneLine(t *testing.T) {
	h := newHome(t)
	h.config = h.dir
	got := finish(t, h.command("credentials"))
	if got.code != 1 || got.stdout != "" || !strings.HasPrefix(got.stderr, "entraws failed: ") || strings.Count(got.stderr, "\n") != 1 {
		t.Fatalf("got %+v", got)
	}
}

func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		text, err := os.ReadFile(path)
		files[path] = string(text)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

const azure = "azure_tenant_id = example.com\nazure_app_id_uri = https://example.com/app\n"

func TestSetupDryRunWritesNothing(t *testing.T) {
	h := newHome(t)
	h.write(t, h.config, "[profile work]\n"+azure)
	h.write(t, h.credentials, "[work]\naws_access_key_id = id\naws_secret_access_key = secret\naws_session_token = token\n")
	before := snapshot(t, h.dir)
	got := finish(t, h.command("setup", "--dry-run"))
	if got.code != 0 || got.stderr != "" || !strings.HasPrefix(got.stdout, "Dry run: nothing is written.\n") || !strings.Contains(got.stdout, "work: would use entraws") {
		t.Fatalf("got %+v", got)
	}
	if !maps.Equal(snapshot(t, h.dir), before) {
		t.Fatal("a file changed")
	}
}

func TestWorkerDoesNotKeepTheAWSCommandWaiting(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "worker")
	cmd := exec.Command(self)
	cmd.Env = append(os.Environ(), roleVariable+"=starter", "ENTRAWS_TEST_FILE="+file)
	ownGroup(cmd)
	start := time.Now()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var pid int
	var args string
	for range 100 {
		if text, err := os.ReadFile(file); err == nil {
			if name, rest, ok := strings.Cut(strings.TrimSpace(string(text)), " "); ok {
				if _, err := fmt.Sscan(name, &pid); err != nil {
					t.Fatal(err)
				}
				args = rest
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if args != "login --auto --after none --profile stage" {
		t.Fatalf("got %q", args)
	}
	worker, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = worker.Kill() }()
	interruptGroup(t, cmd)
	// Reads until every copy of stdout is closed.
	if out, err := io.ReadAll(stdout); err != nil || strings.TrimSpace(string(out)) != "started" {
		t.Fatalf("got %q, %v", out, err)
	}
	// The interrupt can end the starter with an error.
	_ = cmd.Wait()
	if waited := time.Since(start); waited > 2*time.Second {
		t.Fatalf("stdout stayed open for %s", waited)
	}
	time.Sleep(200 * time.Millisecond)
	expectRunning(t, worker)
}

func TestInterruptEndsAWaitingLogin(t *testing.T) {
	h := newHome(t)
	h.write(t, h.config, "[profile t]\n"+azure)
	err := filelock.With(context.Background(), filepath.Join(h.dir, ".entraws"), func() error {
		cmd := h.command("login", "--profile", "t")
		ownGroup(cmd)
		if err := cmd.Start(); err != nil {
			return err
		}
		ended := make(chan struct{})
		go func() { _ = cmd.Wait(); close(ended) }()
		select {
		case <-ended:
			t.Fatalf("did not wait: %s", cmd.ProcessState)
		case <-time.After(3 * time.Second):
		}
		start := time.Now()
		interruptGroup(t, cmd)
		select {
		case <-ended:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatal("still running")
		}
		if code := cmd.ProcessState.ExitCode(); code != 130 || time.Since(start) > 2*time.Second {
			t.Fatalf("exit code %d after %s", code, time.Since(start))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
