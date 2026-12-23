package browser

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"sync"

	"github.com/itsthangtran/entraws/internal/usererr"
)

var errClosed = errors.New("The browser closed") //nolint:staticcheck // Shown to the user as a sentence.

type event struct {
	method    string
	params    jsontext.Value
	sessionID string
}

type reply struct {
	result jsontext.Value
	err    error
}

// conn speaks the Chrome DevTools Protocol: JSON messages that end with a zero byte.
type conn struct {
	// closed is closed when the browser is gone.
	closed chan struct{}

	writing  sync.Mutex
	commands io.Writer

	mu       sync.Mutex
	lastID   int
	pending  map[int]chan reply
	onEvent  func(event)
	ended    bool
	answered bool
}

// connect starts one goroutine, which ends with the events.
func connect(events io.Reader, commands io.Writer) *conn {
	c := &conn{closed: make(chan struct{}), commands: commands, pending: map[int]chan reply{}}
	go c.read(events)
	return c
}

// listen sets the function that gets every event. It must not block or call send.
func (c *conn) listen(onEvent func(event)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.onEvent = onEvent
}

func (c *conn) read(events io.Reader) {
	defer c.end()
	reader := bufio.NewReader(events)
	for {
		message, err := reader.ReadBytes(0)
		if err != nil {
			return
		}
		c.receive(message[:len(message)-1])
	}
}

func (c *conn) receive(text []byte) {
	var message struct {
		ID     int            `json:"id"`
		Result jsontext.Value `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
		Method    string         `json:"method"`
		Params    jsontext.Value `json:"params"`
		SessionID string         `json:"sessionId"`
	}
	// A page title can hold half of a character pair.
	err := json.Unmarshal(text, &message, jsontext.AllowInvalidUTF8(true))
	c.mu.Lock()
	c.answered = true
	call, onEvent := c.pending[message.ID], c.onEvent
	delete(c.pending, message.ID)
	c.mu.Unlock()
	switch {
	case call != nil && err != nil:
		call <- reply{err: err}
	case err != nil:
	case call != nil && message.Error != nil:
		call <- reply{err: errors.New(message.Error.Message)}
	case call != nil:
		call <- reply{result: message.Result}
	case message.Method != "" && onEvent != nil:
		onEvent(event{message.Method, message.Params, message.SessionID})
	}
}

// end fails every call that still waits.
func (c *conn) end() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ended {
		return
	}
	c.ended = true
	for _, call := range c.pending {
		call <- reply{err: errClosed}
	}
	clear(c.pending)
	close(c.closed)
}

// closeReason tells a closed window from a browser that never worked.
func (c *conn) closeReason() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.answered {
		return errCancelled()
	}
	return usererr.New("Cannot start the browser: it closed before it answered. The company policy RemoteDebuggingAllowed may block entraws, or the browser cannot use ~/.entraws/chrome")
}

// send waits for the answer. result can be nil.
func (c *conn) send(ctx context.Context, method string, params any, sessionID string, result any) error {
	call := make(chan reply, 1)
	c.mu.Lock()
	if c.ended {
		c.mu.Unlock()
		return errClosed
	}
	c.lastID++
	id := c.lastID
	c.pending[id] = call
	c.mu.Unlock()
	if err := c.write(id, method, params, sessionID); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case answer := <-call:
		if answer.err != nil || result == nil {
			return answer.err
		}
		return json.Unmarshal(answer.result, result)
	}
}

func (c *conn) write(id int, method string, params any, sessionID string) error {
	message, err := json.Marshal(struct {
		ID        int    `json:"id"`
		Method    string `json:"method"`
		Params    any    `json:"params,omitzero"`
		SessionID string `json:"sessionId,omitzero"`
	}{id, method, params, sessionID})
	if err != nil {
		return err
	}
	c.writing.Lock()
	defer c.writing.Unlock()
	if _, err := c.commands.Write(append(message, 0)); err != nil {
		// The reader reports that the browser is gone.
		return errClosed
	}
	return nil
}
