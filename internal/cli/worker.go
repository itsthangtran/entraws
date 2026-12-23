package cli

import (
	"os"
	"os/exec"
)

// startWorker signs in from a process that outlives this one. AWS tools read until
// every copy of our output is closed, so the worker gets none of our files.
func startWorker(profile, afterFailureID string) error {
	program, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(program, "login", "--auto", "--after", afterFailureID, "--profile", profile)
	cmd.SysProcAttr = detached()
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
