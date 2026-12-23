//go:build parity

package parity

import (
	"bufio"
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/itsthangtran/entraws/internal/awsconfig"
	"github.com/itsthangtran/entraws/internal/filelock"
	"github.com/itsthangtran/entraws/internal/secret"
)

const lockVariable = "ENTRAWS_TEST_LOCK_DIR"

// The test binary run again is the Go side of the lock test.
func TestMain(m *testing.M) {
	dir := os.Getenv(lockVariable)
	if dir == "" {
		os.Exit(m.Run())
	}
	fmt.Println("waiting")
	if err := filelock.With(context.Background(), dir, func() error {
		fmt.Println("held")
		time.Sleep(time.Minute)
		return nil
	}); err != nil {
		fmt.Println(err)
	}
}

func TestSecretsBothWays(t *testing.T) {
	home, err := awsconfig.HomeDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".entraws")
	store, node, account := secret.New(dir), startOracle(t), "entraws-test-"+rand.Text()
	t.Cleanup(func() {
		switch runtime.GOOS {
		case "darwin":
			_ = exec.Command("/usr/bin/security", "delete-generic-password", "-s", "entraws", "-a", account).Run()
		case "linux":
			_ = exec.Command("secret-tool", "clear", "service", "entraws", "account", account).Run()
		case "windows":
			_ = os.Remove(filepath.Join(dir, account+".dpapi"))
		}
	})
	fromNode := strings.Repeat("aB3+/=:._|-xyz", 300)[:3900]
	if got := node.ask(t, "setSecret", account, fromNode); got != "null" {
		t.Fatal(got)
	}
	if got, found, err := store.Get(t.Context(), account); err != nil || !found || got != fromNode {
		t.Fatalf("Go read %d bytes, %t, %v", len(got), found, err)
	}
	fromGo := strings.Repeat("Zy9|-_.:=/+cba", 300)[:3900]
	if err := store.Set(t.Context(), account, fromGo); err != nil {
		t.Fatal(err)
	}
	compare(t, canonical(t, fromGo), node.ask(t, "getSecret", account))
}

func goSide(t *testing.T, dir string) *exec.Cmd {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self)
	cmd.Env = append(os.Environ(), lockVariable+"="+dir)
	return cmd
}

func nodeSide(_ *testing.T, dir string) *exec.Cmd {
	cmd := exec.Command("node", "--disable-warning=ExperimentalWarning", "--input-type=module", "-e", fmt.Sprintf(`
		import { withLock } from "./src/lock.ts";
		console.log("waiting");
		await withLock(%q, new AbortController().signal, async () => {
			console.log("held");
			await new Promise((done) => setTimeout(done, 60000));
		});`, dir))
	cmd.Dir = "../.."
	return cmd
}

func startSide(t *testing.T, cmd *exec.Cmd) <-chan string {
	t.Helper()
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	lines := make(chan string, 2)
	go func() {
		for scanner := bufio.NewScanner(out); scanner.Scan(); {
			lines <- scanner.Text()
		}
	}()
	expectLine(t, lines, "waiting", 20*time.Second)
	return lines
}

func expectLine(t *testing.T, lines <-chan string, want string, limit time.Duration) {
	t.Helper()
	select {
	case got := <-lines:
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	case <-time.After(limit):
		t.Fatalf("no %q within %s", want, limit)
	}
}

func TestLockExcludesTheOtherVersion(t *testing.T) {
	type side func(*testing.T, string) *exec.Cmd
	for title, pair := range map[string][2]side{"TypeScript holds": {nodeSide, goSide}, "Go holds": {goSide, nodeSide}} {
		t.Run(title, func(t *testing.T) {
			dir := t.TempDir()
			// The second round finds the lock file of the first one.
			for range 2 {
				holder := pair[0](t, dir)
				expectLine(t, startSide(t, holder), "held", 20*time.Second)
				waiter := pair[1](t, dir)
				waiting := startSide(t, waiter)
				select {
				case line := <-waiting:
					t.Fatalf("%q while the lock was held", line)
				case <-time.After(600 * time.Millisecond):
				}
				_ = holder.Process.Kill()
				expectLine(t, waiting, "held", 2*time.Second)
				_ = waiter.Process.Kill()
				_ = waiter.Wait()
			}
		})
	}
}
