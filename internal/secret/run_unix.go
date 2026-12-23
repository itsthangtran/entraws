//go:build !windows

package secret

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
	"unicode"
)

type result struct {
	code   int
	stdout string
	stderr string
}

// errTimedOut means that the program was stopped at the deadline.
var errTimedOut = errors.New("timed out")

// run passes input on stdin, because other users can see the arguments.
func run(ctx context.Context, program string, args []string, input string) (result, error) {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.WaitDelay = time.Second
	cmd.Stdin = strings.NewReader(input)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	// Checked before the exit code, because a stopped program has none.
	if err != nil && ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return result{}, errTimedOut
		}
		return result{}, context.Cause(ctx)
	}
	if cmd.ProcessState == nil {
		return result{}, err
	}
	return result{
		code:   cmd.ProcessState.ExitCode(),
		stdout: strings.TrimRightFunc(stdout.String(), unicode.IsSpace),
		stderr: strings.TrimSpace(stderr.String()),
	}, nil
}
