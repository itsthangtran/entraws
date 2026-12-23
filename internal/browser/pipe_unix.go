//go:build !windows

package browser

import (
	"os"
	"os/exec"
	"syscall"
)

// attachPipe gives the browser its ends of the pipes as file descriptors 3 and 4.
func attachPipe(cmd *exec.Cmd, commands, events *os.File) error {
	cmd.ExtraFiles = []*os.File{commands, events}
	// Ctrl+C in the terminal must reach only entraws. A browser that dies first
	// would look like a window that the user closed.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return nil
}
