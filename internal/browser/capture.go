// Package browser signs in with the user's own Chrome or Edge.
package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/itsthangtran/entraws/internal/saml"
	"github.com/itsthangtran/entraws/internal/usererr"
)

// The first start after a boot can take over 20 seconds.
const startLimit = 40 * time.Second

var (
	// ErrTimeout means that the browser or the user took too long.
	ErrTimeout = errors.New("timed out")
	// ErrCancelled means that the user closed the window.
	ErrCancelled = errors.New("cancelled")
)

func errCancelled() error {
	return usererr.Wrap(ErrCancelled, "Sign-in was cancelled.")
}

type Options struct {
	URL string
	// RequestID is the id in URL. A response to another request is ignored.
	RequestID string
	// Timeout starts when the browser has a page.
	Timeout     time.Duration
	Headless    bool
	UserDataDir string
}

// CaptureSAML opens the address and returns the SAML response that Entra ID sends
// to AWS. The browser is gone when it returns.
func CaptureSAML(ctx context.Context, options Options) (string, error) {
	if ctx.Err() != nil {
		return "", context.Cause(ctx)
	}
	browser, err := launch(options.UserDataDir, options.Headless)
	if err != nil {
		return "", err
	}
	response, err := waitForSAML(ctx, browser.conn, options)
	browser.close()
	// An interrupt also closes the browser, and that is not a closed window.
	if ctx.Err() != nil {
		return "", context.Cause(ctx)
	}
	return response, err
}

type outcome struct {
	response string
	err      error
}

func waitForSAML(ctx context.Context, browser *conn, options Options) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	page := make(chan string, 1)
	outcomes := make(chan outcome, 1)
	finish := func(response string, err error) {
		select {
		case outcomes <- outcome{response, err}:
		default:
		}
	}

	pageID := ""
	browser.listen(func(e event) {
		switch e.method {
		case "Target.targetCreated":
			var created struct {
				TargetInfo struct {
					TargetID string `json:"targetId"`
					Type     string `json:"type"`
				} `json:"targetInfo"`
			}
			if json.Unmarshal(e.params, &created) == nil && created.TargetInfo.Type == "page" && pageID == "" {
				pageID = created.TargetInfo.TargetID
				page <- pageID
			}
		case "Target.targetDestroyed":
			var destroyed struct {
				TargetID string `json:"targetId"`
			}
			if json.Unmarshal(e.params, &destroyed) == nil && destroyed.TargetID == pageID {
				finish("", errCancelled())
			}
		case "Fetch.requestPaused":
			go answerPaused(ctx, browser, e, options.RequestID, func(response string) { finish(response, nil) })
		}
	})

	limit, message := time.NewTimer(startLimit), "The browser did not start in time."
	defer limit.Stop()
	go func() {
		if err := browser.send(ctx, "Target.setDiscoverTargets", map[string]bool{"discover": true}, "", nil); err != nil && !errors.Is(err, errClosed) {
			finish("", err)
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return "", context.Cause(ctx)
		case <-limit.C:
			return "", usererr.Wrap(ErrTimeout, "%s", message)
		case id := <-page:
			limit.Reset(options.Timeout)
			message = "Sign-in timed out."
			go func() {
				// The closed channel reports a browser that is gone.
				if err := openPage(ctx, browser, id, options.URL); err != nil && !errors.Is(err, errClosed) {
					finish("", err)
				}
			}()
		case result := <-outcomes:
			return result.response, result.err
		case <-browser.closed:
			select {
			case result := <-outcomes:
				return result.response, result.err
			default:
				return "", browser.closeReason()
			}
		}
	}
}

// openPage loads the address after the browser has started to hold back requests to AWS.
func openPage(ctx context.Context, browser *conn, pageID, address string) error {
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err := browser.send(ctx, "Target.attachToTarget", map[string]any{"targetId": pageID, "flatten": true}, "", &attached); err != nil {
		return err
	}
	type pattern struct {
		URLPattern string `json:"urlPattern"`
	}
	patterns := map[string][]pattern{"patterns": {
		{"https://signin.aws.amazon.com/saml"},
		{"https://signin.aws.amazon.com.mcas.ms/saml"},
	}}
	if err := browser.send(ctx, "Fetch.enable", patterns, attached.SessionID, nil); err != nil {
		return err
	}
	var navigated struct {
		ErrorText string `json:"errorText"`
	}
	if err := browser.send(ctx, "Page.navigate", map[string]string{"url": address}, attached.SessionID, &navigated); err != nil {
		return err
	}
	// An aborted load means that the window closed, and Target.targetDestroyed reports that.
	if navigated.ErrorText != "" && navigated.ErrorText != "net::ERR_ABORTED" {
		return usererr.New("Cannot reach login.microsoftonline.com. Check your network or VPN.")
	}
	return nil
}

// answerPaused reports the SAML response and keeps it from AWS, or lets the request go on.
func answerPaused(ctx context.Context, browser *conn, e event, wantedID string, found func(string)) {
	var paused struct {
		RequestID string `json:"requestId"`
		Request   struct {
			Method   string `json:"method"`
			PostData string `json:"postData"`
		} `json:"request"`
	}
	if json.Unmarshal(e.params, &paused) != nil {
		return
	}
	response := ""
	if paused.Request.Method == http.MethodPost {
		response = readResponse(paused.Request.PostData, wantedID)
	}
	if response == "" {
		_ = browser.send(ctx, "Fetch.continueRequest", map[string]string{"requestId": paused.RequestID}, e.sessionID, nil)
		return
	}
	// Reported first, because the browser can end before it has shown the page.
	found(response)
	_ = browser.send(ctx, "Fetch.fulfillRequest", map[string]any{
		"requestId":    paused.RequestID,
		"responseCode": http.StatusOK,
		"body":         base64.StdEncoding.EncodeToString([]byte("Signed in. You can close this window.")),
	}, e.sessionID, nil)
}

// readResponse returns the SAML response unchanged, or nothing for another request.
func readResponse(form, wantedID string) string {
	// After an error, the fields that ParseQuery could read are still there.
	fields, _ := url.ParseQuery(form)
	response := fields.Get("SAMLResponse")
	if !bytes.Contains(saml.DecodeBase64(response), []byte(`InResponseTo="id`+wantedID+`"`)) {
		return ""
	}
	return response
}
