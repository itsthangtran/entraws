//go:build rehearsal && !windows

package cli

import (
	"os/exec"
	"syscall"
	"testing"
)

func terminate(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
}

func isRunning(pid string) bool { return exec.Command("ps", "-p", pid).Run() == nil }
