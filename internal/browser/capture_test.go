package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/itsthangtran/entraws/internal/usererr"
)

const requestID = "11111111-1111-4111-8111-111111111111"

func samlResponse(id, padding string) string {
	return base64.StdEncoding.EncodeToString([]byte(`<Response InResponseTo="id` + id + `"/>` + padding))
}

func samlForm(response, target string) string {
	return `<form method="post" action="https://signin.aws.amazon.com/saml" target="` + target + `"><input name="SAMLResponse" value="` + response + `"></form>`
}

const submit = `<script>document.forms[0].submit()</script>`

// site serves the test pages and reports each requested path.
func site(t *testing.T) (string, <-chan string) {
	t.Helper()
	good := samlForm(samlResponse(requestID, ""), "_self")
	pages := map[string]string{
		"/good":     good + submit,
		"/large":    samlForm(samlResponse(requestID, strings.Repeat("x", 200_000)), "_self") + submit,
		"/hostile":  `<iframe name="other"></iframe>` + samlForm(samlResponse("other", ""), "other") + good + `<script>document.forms[0].submit();setTimeout(() => document.forms[1].submit(), 500)</script>`,
		"/idle":     "waiting",
		"/password": `<form method="post" action="/good"><input name="passwd" value="hunter2"></form>` + submit,
	}
	requested := make(chan string, 100)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested <- r.URL.Path
		if r.URL.Path == "/held" {
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, pages[r.URL.Path])
	}))
	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})
	return server.URL, requested
}

// dataDir is not t.TempDir, because Windows can keep files of an ended browser for a moment.
func dataDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "entraws-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for range 50 {
			if err = os.RemoveAll(dir); err == nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Log(err)
	})
	return dir
}

func options(t *testing.T, url string) Options {
	return Options{URL: url, RequestID: requestID, Timeout: 20 * time.Second, Headless: true, UserDataDir: dataDir(t)}
}

func expectNoBrowserLeft(t *testing.T, dir string) {
	t.Helper()
	name := filepath.Base(dir)
	running := func() string {
		cmd := exec.Command("pgrep", "-f", name)
		if runtime.GOOS == "windows" {
			cmd = exec.Command("powershell.exe", "-NoProfile", "-Command",
				`Get-CimInstance Win32_Process -Filter "Name='chrome.exe' or Name='msedge.exe'" | Where-Object CommandLine -like '*`+name+`*' | ForEach-Object ProcessId`)
		}
		out, err := cmd.Output()
		// pgrep exits with 1 when it finds nothing.
		if exit, ok := errors.AsType[*exec.ExitError](err); err != nil && (!ok || exit.ExitCode() != 1) {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	left := running()
	for i := 0; i < 20 && left != ""; i++ {
		time.Sleep(100 * time.Millisecond)
		left = running()
	}
	if left != "" {
		t.Fatalf("browser processes are left: %s", left)
	}
}

func expectCapture(t *testing.T, path, want string) Options {
	t.Helper()
	origin, _ := site(t)
	o := options(t, origin+path)
	got, err := CaptureSAML(t.Context(), o)
	if err != nil || got != want {
		t.Fatalf("got %d bytes, %v", len(got), err)
	}
	return o
}

func TestReturnsTheSAMLResponseUnchanged(t *testing.T) {
	o := expectCapture(t, "/good", samlResponse(requestID, ""))
	expectNoBrowserLeft(t, o.UserDataDir)
}

func TestReturnsALargeSAMLResponse(t *testing.T) {
	expectCapture(t, "/large", samlResponse(requestID, strings.Repeat("x", 200_000)))
}

func TestIgnoresAResponseToAnotherRequest(t *testing.T) {
	expectCapture(t, "/hostile", samlResponse(requestID, ""))
}

func TestReadsAFormWithDamagedFields(t *testing.T) {
	response := samlResponse(requestID, "")
	for _, form := range []string{
		"SAMLResponse=" + strings.ReplaceAll(response, "=", "%3D") + "&RelayState=%zz",
		"a;b=c&SAMLResponse=" + response[:20] + "%0D%0A" + response[20:],
	} {
		if got := readResponse(form, requestID); strings.ReplaceAll(got, "\r\n", "") != response {
			t.Errorf("%s: got %q", form, got)
		}
	}
	if got := readResponse("SAMLResponse="+response, "other"); got != "" {
		t.Errorf("accepted %q", got)
	}
}

func TestNeverReceivesPasswordTypedInBrowser(t *testing.T) {
	origin, _ := site(t)
	o := options(t, origin+"/password")
	browser, err := start(o.UserDataDir, true)
	if err != nil {
		t.Fatal(err)
	}
	// The raw bytes, so that no message can be missed.
	var received bytes.Buffer
	w := newWindow(browser, io.TeeReader(browser.events, &received))
	response, err := waitForSAML(t.Context(), w.conn, o)
	w.close()
	if err != nil || response != samlResponse(requestID, "") {
		t.Fatalf("got %q, %v", response, err)
	}
	if !bytes.Contains(received.Bytes(), []byte("SAMLResponse")) {
		t.Fatal("the recording is not complete")
	}
	if bytes.Contains(received.Bytes(), []byte("hunter2")) {
		t.Fatal("entraws received the password")
	}
}

func TestTimesOutWhenNothingIsSubmitted(t *testing.T) {
	origin, _ := site(t)
	o := options(t, origin+"/idle")
	o.Timeout = 1500 * time.Millisecond
	start := time.Now()
	_, err := CaptureSAML(t.Context(), o)
	if !errors.Is(err, ErrTimeout) || err.Error() != "Sign-in timed out." {
		t.Fatalf("got %v", err)
	}
	if waited := time.Since(start); waited > startLimit {
		t.Fatalf("waited %s", waited)
	}
	expectNoBrowserLeft(t, o.UserDataDir)
}

func slowBrowser(delay time.Duration, navigated chan<- time.Time) (*conn, func()) {
	return fakeBrowser(func(id int, method string) []string {
		switch method {
		case "Target.setDiscoverTargets":
			time.Sleep(delay)
			return []string{`{"method":"Target.targetCreated","params":{"targetInfo":{"targetId":"page","type":"page"}}}`, resultFor(id, "{}")}
		case "Page.navigate":
			navigated <- time.Now()
		}
		return []string{resultFor(id, `{"sessionId":"session"}`)}
	})
}

func TestDoesNotCountASlowBrowserStartAsSignInTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		navigated := make(chan time.Time, 1)
		browser, stop := slowBrowser(39*time.Second, navigated)
		defer stop()
		start := time.Now()
		_, err := waitForSAML(t.Context(), browser, Options{URL: "x", RequestID: requestID, Timeout: 10 * time.Second})
		if !errors.Is(err, ErrTimeout) || err.Error() != "Sign-in timed out." {
			t.Fatalf("got %v", err)
		}
		if waited := time.Since(start); waited != 49*time.Second {
			t.Fatalf("waited %s", waited)
		}
		if at := (<-navigated).Sub(start); at != 39*time.Second {
			t.Fatalf("navigated after %s", at)
		}
	})
}

func TestGivesUpOnABrowserThatNeverAnswers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		browser, stop := slowBrowser(time.Hour, nil)
		defer stop()
		start := time.Now()
		_, err := waitForSAML(t.Context(), browser, Options{URL: "x", RequestID: requestID, Timeout: 10 * time.Second})
		if !errors.Is(err, ErrTimeout) || err.Error() != "The browser did not start in time." {
			t.Fatalf("got %v", err)
		}
		if waited := time.Since(start); waited != startLimit {
			t.Fatalf("waited %s", waited)
		}
	})
}

func TestReportsAnUnreachableHost(t *testing.T) {
	// A closed port fails without DNS, which can take long on a busy machine.
	server := httptest.NewServer(nil)
	server.Close()
	_, err := CaptureSAML(t.Context(), options(t, server.URL))
	if shown, ok := errors.AsType[*usererr.Error](err); !ok || !strings.Contains(shown.Error(), "Cannot reach") {
		t.Fatalf("got %v", err)
	}
}

func TestKeepsAResponseThatArrivesJustBeforeTheBrowserEnds(t *testing.T) {
	response := samlResponse(requestID, "")
	for range 100 {
		synctest.Test(t, func(t *testing.T) {
			var end func()
			browser, stop := fakeBrowser(func(id int, method string) []string {
				switch method {
				case "Target.setDiscoverTargets":
					return []string{`{"method":"Target.targetCreated","params":{"targetInfo":{"targetId":"page","type":"page"}}}`, resultFor(id, "{}")}
				case "Page.navigate":
					return []string{resultFor(id, "{}"), `{"method":"Fetch.requestPaused","params":{"requestId":"1","request":{"method":"POST","postData":"SAMLResponse=` + strings.ReplaceAll(response, "=", "%3D") + `"}}}`}
				case "Fetch.fulfillRequest":
					// Never answered: the pipe ends instead.
					go end()
					return nil
				}
				return []string{resultFor(id, "{}")}
			})
			end = stop
			got, err := waitForSAML(t.Context(), browser, Options{URL: "x", RequestID: requestID, Timeout: 10 * time.Second})
			if err != nil || got != response {
				t.Fatalf("got %q, %v", got, err)
			}
			stop()
		})
	}
}

// closePage waits for a request, then closes the window as a user would.
func closePage(t *testing.T, path string) {
	t.Helper()
	origin, requested := site(t)
	o := options(t, origin+path)
	w, err := launch(o.UserDataDir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer w.close()
	waiting := make(chan error, 1)
	go func() {
		_, err := waitForSAML(t.Context(), w.conn, o)
		waiting <- err
	}()
	select {
	case <-requested:
	case err := <-waiting:
		t.Fatalf("ended early: %v", err)
	}
	var targets struct {
		TargetInfos []struct {
			TargetID string `json:"targetId"`
			Type     string `json:"type"`
			URL      string `json:"url"`
		} `json:"targetInfos"`
	}
	pageID := ""
	for range 100 {
		if err := w.send(t.Context(), "Target.getTargets", nil, "", &targets); err != nil {
			t.Fatal(err)
		}
		for _, target := range targets.TargetInfos {
			if target.Type == "page" && (target.URL == o.URL || path == "/held") {
				pageID = target.TargetID
			}
		}
		if pageID != "" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	closed := time.Now()
	if err := w.send(t.Context(), "Target.closeTarget", map[string]string{"targetId": pageID}, "", nil); err != nil {
		t.Fatal(err)
	}
	if err := <-waiting; !errors.Is(err, ErrCancelled) || err.Error() != "Sign-in was cancelled." {
		t.Fatalf("got %v", err)
	}
	if waited := time.Since(closed); waited > 2*time.Second {
		t.Fatalf("waited %s", waited)
	}
}

func TestIsCancelledWhenTheWindowCloses(t *testing.T) { closePage(t, "/idle") }

func TestIsCancelledWhenTheWindowClosesBeforeThePageLoads(t *testing.T) { closePage(t, "/held") }

func TestReportsABrowserThatCannotStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-executable")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENTRAWS_BROWSER", path)
	_, err := CaptureSAML(t.Context(), options(t, "http://127.0.0.1:9/"))
	shown, ok := errors.AsType[*usererr.Error](err)
	if !ok || errors.Is(err, ErrCancelled) || !strings.HasPrefix(shown.Error(), "Cannot start the browser: ") {
		t.Fatalf("got %v", err)
	}
}

func TestReportsABrowserThatEndsAtOnce(t *testing.T) {
	// The test binary rejects the browser switches and exits.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENTRAWS_BROWSER", self)
	_, err = CaptureSAML(t.Context(), options(t, "http://127.0.0.1:9/"))
	if err == nil || errors.Is(err, ErrCancelled) || !strings.Contains(err.Error(), "RemoteDebuggingAllowed") {
		t.Fatalf("got %v", err)
	}
}

func TestAnInterruptIsNotAClosedWindow(t *testing.T) {
	origin, requested := site(t)
	o := options(t, origin+"/idle")
	interrupted := errors.New("interrupted")
	ctx, cancel := context.WithCancelCause(t.Context())
	go func() {
		<-requested
		cancel(interrupted)
	}()
	if _, err := CaptureSAML(ctx, o); !errors.Is(err, interrupted) || errors.Is(err, ErrCancelled) {
		t.Fatalf("got %v", err)
	}
	expectNoBrowserLeft(t, o.UserDataDir)
}
