package browser

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"github.com/itsthangtran/entraws/internal/usererr"
)

const exitWait = 5 * time.Second

// process is a running browser and our ends of its two pipes.
type process struct {
	cmd      *exec.Cmd
	exited   chan struct{}
	events   *os.File
	commands *os.File
}

type window struct {
	*conn
	process *process
	closing sync.Once
}

func launch(userDataDir string, headless bool) (*window, error) {
	browser, err := start(userDataDir, headless)
	if err != nil {
		return nil, err
	}
	return newWindow(browser, browser.events), nil
}

func newWindow(browser *process, events io.Reader) *window {
	return &window{conn: connect(events, browser.commands), process: browser}
}

func start(userDataDir string, headless bool) (*process, error) {
	if !headless && !hasScreen() {
		return nil, usererr.New("Sign-in needs a browser window, and this session has no display. Run entraws login on the desktop.")
	}
	path, err := findBrowser()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(userDataDir, 0o700); err != nil {
		return nil, err
	}
	args := []string{
		"--remote-debugging-pipe",
		"--user-data-dir=" + userDataDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--window-size=520,720",
	}
	if headless {
		args = append(args, "--headless=new")
	}
	if runtime.GOOS == "windows" {
		// Without this, Chrome started as administrator restarts itself and drops the pipe.
		args = append(args, "--do-not-de-elevate")
	}
	return startWithPipes(exec.Command(path, append(args, "about:blank")...))
}

func startWithPipes(cmd *exec.Cmd) (_ *process, err error) {
	commandRead, commandWrite, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	eventRead, eventWrite, err := os.Pipe()
	if err != nil {
		return nil, errors.Join(err, commandRead.Close(), commandWrite.Close())
	}
	err = attachPipe(cmd, commandRead, eventWrite)
	if err == nil {
		err = cmd.Start()
	}
	// Our copies would keep the pipes open after the browser ends.
	_, _ = commandRead.Close(), eventWrite.Close()
	if err != nil {
		_, _ = commandWrite.Close(), eventRead.Close()
		return nil, usererr.Wrap(err, "Cannot start the browser: %s", err)
	}
	p := &process{cmd: cmd, exited: make(chan struct{}), events: eventRead, commands: commandWrite}
	go func() {
		_ = cmd.Wait()
		close(p.exited)
	}()
	return p, nil
}

// close asks the browser to end, so that it saves its session, and waits for it.
func (w *window) close() {
	w.closing.Do(func() {
		go func() { _ = w.send(context.Background(), "Browser.close", nil, "", nil) }()
		select {
		case <-w.process.exited:
		case <-time.After(exitWait):
			_ = w.process.cmd.Process.Kill()
			<-w.process.exited
		}
		_, _ = w.process.commands.Close(), w.process.events.Close()
		<-w.closed
	})
}
