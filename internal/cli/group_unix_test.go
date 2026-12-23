//go:build !windows

package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func ownGroup(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// interruptGroup does what Ctrl+C in a terminal does.
func interruptGroup(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
}

func expectRunning(t *testing.T, process *os.Process) {
	t.Helper()
	if err := process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("the worker is gone: %v", err)
	}
}

func TestInterruptOfALiveSignInClosesTheBrowserAndRecordsNothing(t *testing.T) {
	requested := make(chan struct{}, 10)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/saml2") {
			requested <- struct{}{}
		}
		_, _ = w.Write([]byte("waiting"))
	}))
	defer server.Close()
	defer server.CloseClientConnections()

	program := "/opt/google/chrome/chrome"
	if runtime.GOOS == "darwin" {
		program = "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	}
	h := newHome(t)
	h.write(t, h.config, "[profile t]\n"+azure)
	// The real login command, with a browser that finds the test server and needs no
	// screen. A temporary home has no Keychain for the browser either.
	browser := filepath.Join(h.dir, "browser")
	script := fmt.Sprintf("#!/bin/sh\nexec '%s' --headless=new --use-mock-keychain --password-store=basic --ignore-certificate-errors '--host-resolver-rules=MAP login.microsoftonline.com %s' \"$@\"\n", program, server.Listener.Addr())
	if err := os.WriteFile(browser, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, signal := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		cmd := h.command("login", "--profile", "t")
		cmd.Env = append(cmd.Env, "ENTRAWS_BROWSER="+browser, "DISPLAY=:0")
		ownGroup(cmd)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		ended := make(chan struct{})
		go func() { _ = cmd.Wait(); close(ended) }()
		select {
		case <-requested:
		case <-ended:
			t.Fatalf("ended early: %s", stderr.String())
		case <-time.After(40 * time.Second):
			t.Fatal("the browser did not open the page")
		}
		// Twice, as an impatient user does.
		for range 2 {
			if err := syscall.Kill(-cmd.Process.Pid, signal); err != nil {
				t.Fatal(err)
			}
			time.Sleep(20 * time.Millisecond)
		}
		<-ended
		if code := cmd.ProcessState.ExitCode(); code != 130 || stderr.String() != "" {
			t.Fatalf("%s: exit code %d, %s", signal, code, stderr.String())
		}
		// The helpers of the browser end a moment after it.
		running := func() string {
			out, _ := exec.Command("pgrep", "-fl", h.dir+"/.entraws/chrome").Output()
			return string(out)
		}
		left := running()
		for deadline := time.Now().Add(5 * time.Second); left != "" && time.Now().Before(deadline); left = running() {
			time.Sleep(100 * time.Millisecond)
		}
		if left != "" {
			t.Fatalf("%s: browser processes are left: %s", signal, left)
		}
		if files, err := filepath.Glob(filepath.Join(h.dir, ".entraws", "failure-*")); err != nil || len(files) > 0 {
			t.Fatalf("%s: got %v, %v", signal, files, err)
		}
	}
}
