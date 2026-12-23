//go:build rehearsal

package cli

import (
	"os/exec"
	"strings"
	"testing"
)

func terminate(t *testing.T, _ *exec.Cmd) { t.Fatal("Windows has no such signal") }

func isRunning(pid string) bool {
	out, _ := exec.Command("tasklist", "/FI", "PID eq "+pid, "/NH").Output()
	return strings.Contains(string(out), pid)
}
