package browser

import (
	"bufio"
	"encoding/json/v2"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// fakeBrowser answers each command with the messages that answer returns.
// A goroutine that conn leaves behind fails the synctest bubble around it.
func fakeBrowser(answer func(id int, method string) []string) (*conn, func()) {
	commandRead, commandWrite := io.Pipe()
	eventRead, eventWrite := io.Pipe()
	go func() {
		commands := bufio.NewReader(commandRead)
		for {
			text, err := commands.ReadBytes(0)
			if err != nil {
				_ = eventWrite.Close()
				return
			}
			var command struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
			}
			if err := json.Unmarshal(text[:len(text)-1], &command); err != nil {
				panic(err)
			}
			for _, message := range answer(command.ID, command.Method) {
				if _, err := io.WriteString(eventWrite, message+"\x00"); err != nil {
					return
				}
			}
		}
	}()
	c := connect(eventRead, commandWrite)
	return c, func() {
		_ = commandWrite.Close()
		<-c.closed
	}
}

func resultFor(id int, result string) string {
	text, err := json.Marshal(id)
	if err != nil {
		panic(err)
	}
	return `{"id":` + string(text) + `,"result":` + result + `}`
}

func TestCDPReadsALargeMessage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		large := strings.Repeat("é", 100_000)
		c, stop := fakeBrowser(func(id int, _ string) []string {
			return []string{`{"method":"Some.event","params":{"title":"\ud800"}}`, resultFor(id, `{"text":"`+large+`"}`)}
		})
		var events []string
		c.listen(func(e event) { events = append(events, e.method) })
		var result struct {
			Text string `json:"text"`
		}
		if err := c.send(t.Context(), "Any.method", nil, "", &result); err != nil {
			t.Fatal(err)
		}
		if result.Text != large || len(events) != 1 {
			t.Fatalf("got %d bytes and events %v", len(result.Text), events)
		}
		stop()
		if !errors.Is(c.closeReason(), ErrCancelled) {
			t.Fatalf("got %v", c.closeReason())
		}
	})
}

func TestCDPFailsEveryCallWhenThePipeEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, stop := fakeBrowser(func(int, string) []string { return nil })
		waiting := make(chan error, 1)
		go func() { waiting <- c.send(t.Context(), "Any.method", nil, "", nil) }()
		time.AfterFunc(time.Second, stop)
		if err := <-waiting; !errors.Is(err, errClosed) {
			t.Fatalf("got %v", err)
		}
		if err := c.send(t.Context(), "Any.method", nil, "", nil); !errors.Is(err, errClosed) {
			t.Fatalf("got %v", err)
		}
		if err := c.closeReason(); errors.Is(err, ErrCancelled) || !strings.Contains(err.Error(), "RemoteDebuggingAllowed") {
			t.Fatalf("got %v", err)
		}
	})
}

func TestCDPReturnsTheErrorOfACommand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, stop := fakeBrowser(func(int, string) []string { return []string{`{"id":1,"error":{"code":-1,"message":"No target"}}`} })
		defer stop()
		if err := c.send(t.Context(), "Any.method", nil, "", nil); err == nil || err.Error() != "No target" {
			t.Fatalf("got %v", err)
		}
	})
}
