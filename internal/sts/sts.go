// Package sts exchanges a SAML response for AWS keys.
package sts

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/itsthangtran/entraws/internal/awsconfig"
	"github.com/itsthangtran/entraws/internal/saml"
	"github.com/itsthangtran/entraws/internal/usererr"
)

const (
	timeout       = 15 * time.Second
	maxReplyBytes = 1 << 20
)

type Credentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
	// Expiration is in UTC with milliseconds.
	Expiration string
}

type reply struct {
	Error struct {
		Code    string
		Message string
	}
	AssumeRoleWithSAMLResponse struct {
		AssumeRoleWithSAMLResult struct {
			Credentials *struct {
				AccessKeyID     string `json:"AccessKeyId"`
				SecretAccessKey string
				SessionToken    string
				// Expiration is a number of seconds or a text.
				Expiration any
			}
		}
	}
}

// AssumeRole returns the keys of role. It uses the company proxy from the environment.
func AssumeRole(ctx context.Context, profile awsconfig.Profile, role saml.Role, assertion string) (Credentials, error) {
	return assumeRole(ctx, newTransport(), profile, role, assertion)
}

func assumeRole(ctx context.Context, transport *http.Transport, profile awsconfig.Profile, role saml.Role, assertion string) (Credentials, error) {
	answer, err := post(ctx, transport, "sts."+profile.Region+".amazonaws.com", url.Values{
		"Action":          {"AssumeRoleWithSAML"},
		"Version":         {"2011-06-15"},
		"RoleArn":         {role.RoleARN},
		"PrincipalArn":    {role.PrincipalARN},
		"SAMLAssertion":   {assertion},
		"DurationSeconds": {strconv.Itoa(profile.DurationSeconds)},
	})
	if err != nil {
		return Credentials{}, err
	}
	keys := answer.AssumeRoleWithSAMLResponse.AssumeRoleWithSAMLResult.Credentials
	if keys == nil {
		hint := ""
		if strings.Contains(answer.Error.Message, "DurationSeconds") {
			hint = "\nLower azure_default_duration_hours for this profile."
		}
		return Credentials{}, usererr.New("AWS STS: %s: %s%s", cmp.Or(answer.Error.Code, "UnknownError"), answer.Error.Message, hint)
	}
	expiration, err := parseExpiration(keys.Expiration)
	if err != nil {
		return Credentials{}, err
	}
	return Credentials{
		AccessKeyID:     keys.AccessKeyID,
		SecretAccessKey: keys.SecretAccessKey,
		SessionToken:    keys.SessionToken,
		Expiration:      expiration.UTC().Format("2006-01-02T15:04:05.000Z"),
	}, nil
}

func parseExpiration(value any) (time.Time, error) {
	switch value := value.(type) {
	case float64:
		return time.UnixMilli(int64(value * 1000)), nil
	case string:
		if parsed, err := time.Parse(time.RFC3339, value); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, usererr.New("AWS STS returned keys without a valid expiration.")
}

var errBadProxy = errors.New("the proxy address is not valid")

// checkProxy refuses an address that ProxyFromEnvironment would skip without
// an error, because the SAML response would then go around the proxy.
func checkProxy() error {
	address := cmp.Or(os.Getenv("HTTPS_PROXY"), os.Getenv("https_proxy"))
	if address == "" {
		return nil
	}
	if !strings.Contains(address, "://") {
		address = "http://" + address
	}
	// The error of Parse quotes the address with its password.
	proxy, err := url.Parse(address)
	if err != nil || proxy.Hostname() == "" || proxy.RawQuery != "" || proxy.ForceQuery ||
		proxy.Fragment != "" || proxy.Path != "" && proxy.Path != "/" {
		return errBadProxy
	}
	switch proxy.Scheme {
	case "http", "https", "socks5", "socks5h":
		return nil
	}
	return errBadProxy
}

// extraCAs returns nil, which means the CAs of the system, unless the user adds some.
func extraCAs() *x509.CertPool {
	file := os.Getenv("NODE_EXTRA_CA_CERTS")
	if file == "" {
		return nil
	}
	certificates, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		return nil
	}
	pool.AppendCertsFromPEM(certificates)
	return pool
}

func newTransport() *http.Transport {
	return &http.Transport{
		Proxy:           http.ProxyFromEnvironment,
		TLSClientConfig: &tls.Config{RootCAs: extraCAs()},
		OnProxyConnectResponse: func(_ context.Context, _ *url.URL, _ *http.Request, response *http.Response) error {
			if response.StatusCode == http.StatusOK {
				return nil
			}
			return fmt.Errorf("the proxy refused the connection with HTTP %d", response.StatusCode)
		},
		DisableKeepAlives: true,
	}
}

func post(ctx context.Context, transport *http.Transport, host string, form url.Values) (reply, error) {
	var answer reply
	status, body, err := send(ctx, transport, host, form.Encode())
	if ctx.Err() != nil {
		return answer, context.Cause(ctx)
	}
	if err != nil {
		return answer, usererr.New("Cannot reach %s: %s. Check your network or VPN.", host, reason(err))
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return answer, usererr.New("%s answered HTTP %d.", host, status)
	}
	return answer, nil
}

func send(ctx context.Context, transport *http.Transport, host, form string) (int, []byte, error) {
	if err := checkProxy(); err != nil {
		return 0, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+host+"/", strings.NewReader(form))
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded;charset=UTF-8")
	client := http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxReplyBytes))
	return response.StatusCode, body, err
}

// reason never quotes the proxy address, which can hold a password.
func reason(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Sprintf("no answer within %d seconds", int(timeout.Seconds()))
	}
	if operation, ok := errors.AsType[*net.OpError](err); ok && operation.Op == "proxyconnect" {
		return "cannot connect to the proxy"
	}
	for {
		inner := errors.Unwrap(err)
		if inner == nil {
			return err.Error()
		}
		err = inner
	}
}
