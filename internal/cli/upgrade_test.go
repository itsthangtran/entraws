//go:build rehearsal

package cli

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/itsthangtran/entraws/internal/awsconfig"
	"github.com/itsthangtran/entraws/internal/filelock"
	"github.com/itsthangtran/entraws/internal/secret"
	"github.com/itsthangtran/entraws/internal/signin"
	"github.com/itsthangtran/entraws/internal/sts"
)

// rehearsal installs the published 1.1.0 and then the new package over it. Only the
// home folder is real, because macOS finds the Keychain through it.
type rehearsal struct {
	t         *testing.T
	home      string
	prefix    string
	modules   string
	variables []string
}

func (r *rehearsal) output(program string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command(program, args...)
	cmd.Env = r.variables
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		r.t.Fatalf("%s %v: %v: %s%s", program, args, err, out, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

func (r *rehearsal) install(what string) {
	r.t.Helper()
	r.output("npm", "install", "--global", "--prefix", r.prefix, what)
}

// command is what npm puts in PATH.
func (r *rehearsal) command() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(r.prefix, "entraws.cmd")
	}
	return filepath.Join(r.prefix, "bin", "entraws")
}

func (r *rehearsal) launcher() string {
	name := "entraws"
	if runtime.GOOS == "windows" {
		name = "entraws.cmd"
	}
	return filepath.Join(r.home, ".entraws", "bin", name)
}

// withoutNode leaves out every folder of PATH that has Node.js.
func withoutNode(variables []string) []string {
	folders := slices.DeleteFunc(filepath.SplitList(os.Getenv("PATH")), func(folder string) bool {
		for _, name := range []string{"node", "node.exe"} {
			if _, err := os.Stat(filepath.Join(folder, name)); err == nil {
				return true
			}
		}
		return false
	})
	others := slices.DeleteFunc(slices.Clone(variables), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return strings.EqualFold(name, "PATH")
	})
	return append(others, "PATH="+strings.Join(folders, string(filepath.ListSeparator)))
}

func childOf(pid int) string {
	id := strconv.Itoa(pid)
	cmd := exec.Command("pgrep", "-P", id)
	if runtime.GOOS == "windows" {
		cmd = exec.Command("powershell.exe", "-NoProfile", "-Command",
			`Get-CimInstance Win32_Process -Filter "ParentProcessId=`+id+` and Name='entraws.exe'" | ForEach-Object ProcessId`)
	}
	// pgrep exits with 1 when it finds nothing.
	out, _ := cmd.Output()
	return strings.TrimSpace(string(out))
}

func (r *rehearsal) removeKeys(name string) {
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("/usr/bin/security", "delete-generic-password", "-s", "entraws", "-a", name).Run()
	case "linux":
		_ = exec.Command("secret-tool", "clear", "service", "entraws", "account", name).Run()
	case "windows":
		_ = os.Remove(filepath.Join(r.home, ".entraws", name+".dpapi"))
	}
}

// script returns the arguments of node that run code with a file of 1.1.0 as "old".
func (r *rehearsal) script(file, code string) []string {
	r.t.Helper()
	url := "file:///" + strings.TrimPrefix(filepath.ToSlash(filepath.Join(r.modules, "entraws", "out", file)), "/")
	return []string{"--input-type=module", "-e", `import * as old from ` + quote(r.t, url) + `; ` + code}
}

// A user who goes back to 1.1.0 keeps the keys.
func (r *rehearsal) expectOldVersionReadsNewKeys(keys string) {
	r.t.Helper()
	name := "rehearsal-" + rand.Text()
	r.t.Cleanup(func() { r.removeKeys(name) })
	if err := secret.New(filepath.Join(r.home, ".entraws")).Set(context.Background(), name, keys); err != nil {
		r.t.Fatal(err)
	}
	if got := r.output("node", r.script("store.js", `console.log(await old.getSecret(`+quote(r.t, name)+`));`)...); got != keys {
		r.t.Fatalf("1.1.0 read %s", got)
	}
}

// Both versions can be installed side by side, and they share one browser profile.
func (r *rehearsal) expectOneLockForBothVersions() {
	r.t.Helper()
	dir := filepath.Join(r.home, ".entraws")
	err := filelock.With(context.Background(), dir, func() error {
		got := r.output("node", r.script("lock.js", `await old.withLock(`+quote(r.t, dir)+`, AbortSignal.timeout(1000), async () => {})
			.then(() => console.log("entered"), (error) => console.log(error.name));`)...)
		if got != "TimeoutError" {
			r.t.Fatalf("1.1.0 did not wait for the new version: %s", got)
		}
		return nil
	})
	if err != nil {
		r.t.Fatal(err)
	}

	holder := exec.Command("node", r.script("lock.js", `await old.withLock(`+quote(r.t, dir)+`, new AbortController().signal, async () => {
		console.log("held");
		for await (const _ of process.stdin);
	});`)...)
	holder.Env = r.variables
	stdin, err := holder.StdinPipe()
	if err != nil {
		r.t.Fatal(err)
	}
	stdout, err := holder.StdoutPipe()
	if err != nil {
		r.t.Fatal(err)
	}
	if err := holder.Start(); err != nil {
		r.t.Fatal(err)
	}
	line, _ := bufio.NewReader(stdout).ReadString('\n')
	if strings.TrimSpace(line) != "held" {
		_ = holder.Process.Kill()
		r.t.Fatalf("1.1.0 did not take the lock: %q", line)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	waited := filelock.With(ctx, dir, func() error { return nil })
	_ = stdin.Close()
	if err := holder.Wait(); err != nil {
		r.t.Fatal(err)
	}
	if !errors.Is(waited, context.DeadlineExceeded) {
		r.t.Fatalf("the new version did not wait for 1.1.0: %v", waited)
	}
}

func quote(t *testing.T, value string) string {
	t.Helper()
	text, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func TestUpgradeFrom110(t *testing.T) {
	tarball := os.Getenv("ENTRAWS_TARBALL")
	if os.Getenv("CI") == "" || tarball == "" {
		t.Fatal("this test writes to ~/.entraws, so it runs only in CI, with ENTRAWS_TARBALL set")
	}
	home, err := awsconfig.HomeDir()
	if err != nil {
		t.Fatal(err)
	}
	files := t.TempDir()
	config := filepath.Join(files, "config")
	r := &rehearsal{t: t, home: home, prefix: t.TempDir()}
	r.modules = filepath.Join(r.prefix, "lib", "node_modules")
	if runtime.GOOS == "windows" {
		r.modules = filepath.Join(r.prefix, "node_modules")
	}
	r.variables = append(os.Environ(), "AWS_CONFIG_FILE="+config, "AWS_SHARED_CREDENTIALS_FILE="+filepath.Join(files, "credentials"))
	name := "rehearsal-" + rand.Text()
	if err := os.WriteFile(config, []byte("[profile "+name+"]\n"+azure), 0o600); err != nil {
		t.Fatal(err)
	}
	profile, err := awsconfig.ReadProfile(name, func(string) string { return config })
	if err != nil {
		t.Fatal(err)
	}

	r.install("entraws@1.1.0")
	r.output(r.command(), "setup")
	t.Cleanup(func() { r.removeKeys(name) })
	expiration := time.Now().Add(2 * time.Hour).UTC().Format("2006-01-02T15:04:05.000Z")
	keys := signin.EncodeKeys(signin.Keys{
		Credentials: sts.Credentials{AccessKeyID: "ASIAFAKE", SecretAccessKey: "fake/secret+", SessionToken: "faketoken==", Expiration: expiration},
		Fingerprint: signin.Fingerprint(profile),
	})
	r.output("node", r.script("store.js", `await old.setSecret(`+quote(t, name)+`, `+quote(t, keys)+`);`)...)
	r.expectOldVersionReadsNewKeys(keys)
	r.expectOneLockForBothVersions()
	want := `{"Version":1,"AccessKeyId":"ASIAFAKE","SecretAccessKey":"fake/secret+","SessionToken":"faketoken==","Expiration":"` + expiration + `"}`

	r.install(tarball)
	if got := r.output(r.launcher(), "credentials", "--profile", name); got != want {
		t.Fatalf("the old launcher printed %s", got)
	}

	r.output(r.command(), "setup")
	withNode := r.variables
	r.variables = withoutNode(withNode)
	if got := r.output(r.launcher(), "credentials", "--profile", name); got != want {
		t.Fatalf("the new launcher printed %s", got)
	}
	r.variables = withNode
	if text, err := os.ReadFile(r.launcher()); err != nil || strings.Contains(string(text), "node=") {
		t.Fatalf("the launcher still needs Node.js: %s, %v", text, err)
	}

	// login waits for this lock, so it needs no browser.
	err = filelock.With(context.Background(), filepath.Join(home, ".entraws"), func() error {
		signals := map[string]func(*testing.T, *exec.Cmd){"the whole group": interruptGroup}
		if runtime.GOOS != "windows" {
			signals["only the shim"] = terminate
		}
		for title, send := range signals {
			t.Run("signal to "+title, func(t *testing.T) { r.interruptLogin(t, name, send) })
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (r *rehearsal) interruptLogin(t *testing.T, name string, send func(*testing.T, *exec.Cmd)) {
	cmd := exec.Command("node", filepath.Join(r.modules, "entraws", "out", "cli.js"), "login", "--profile", name)
	cmd.Env = r.variables
	ownGroup(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _ = cmd.Wait(); close(ended) }()
	select {
	case <-ended:
		t.Fatalf("did not wait: %s", cmd.ProcessState)
	case <-time.After(3 * time.Second):
	}
	program := childOf(cmd.Process.Pid)
	if program == "" {
		t.Fatal("the shim started no program")
	}
	send(t, cmd)
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("still running")
	}
	if code := cmd.ProcessState.ExitCode(); code != 130 {
		t.Fatalf("exit code %d", code)
	}
	if isRunning(program) {
		t.Fatalf("the program %s is left", program)
	}
}
