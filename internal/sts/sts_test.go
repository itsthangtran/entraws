package sts

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/itsthangtran/entraws/internal/awsconfig"
	"github.com/itsthangtran/entraws/internal/saml"
	"github.com/itsthangtran/entraws/internal/usererr"
)

const assertion = "PHNhbWw+a+b/c="

var (
	profile = awsconfig.Profile{Region: "eu-west-1", DurationSeconds: 7200}
	role    = saml.Role{
		RoleARN:      "arn:aws:iam::123456789012:role/dev",
		PrincipalARN: "arn:aws:iam::123456789012:saml-provider/entra",
	}
)

// answering sends every connection to a local server and returns the last request.
func answering(t *testing.T, status int, body string) (*http.Transport, *http.Request) {
	t.Helper()
	received := new(http.Request)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		*received = *r
		w.Header().Set("Location", "https://evil.example/")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())
	return &http.Transport{
		DisableKeepAlives: true,
		TLSClientConfig:   &tls.Config{RootCAs: pool, ServerName: "example.com"},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, network, server.Listener.Addr().String())
		},
	}, received
}

func success(expiration string) string {
	return `{"AssumeRoleWithSAMLResponse":{"AssumeRoleWithSAMLResult":{"Credentials":{"AccessKeyId":"id","SecretAccessKey":"secret","SessionToken":"token","Expiration":` + expiration + `}}}}`
}

func failure(t *testing.T, transport *http.Transport) string {
	t.Helper()
	_, err := assumeRole(t.Context(), transport, profile, role, assertion)
	var shown *usererr.Error
	if !errors.As(err, &shown) {
		t.Fatalf("got %v", err)
	}
	if strings.Contains(shown.Error(), assertion) {
		t.Fatal("the message contains the SAML response")
	}
	return shown.Error()
}

func TestPostsTheFormToTheRegionalSTSHost(t *testing.T) {
	transport, received := answering(t, 200, success("1800000000"))
	if _, err := assumeRole(t.Context(), transport, profile, role, assertion); err != nil {
		t.Fatal(err)
	}
	if received.Method != http.MethodPost || received.Host != "sts.eu-west-1.amazonaws.com" || received.URL.Path != "/" {
		t.Errorf("got %s %s%s", received.Method, received.Host, received.URL.Path)
	}
	if accept := received.Header.Get("Accept"); accept != "application/json" {
		t.Errorf("Accept: %s", accept)
	}
	want := url.Values{
		"Action":          {"AssumeRoleWithSAML"},
		"Version":         {"2011-06-15"},
		"RoleArn":         {role.RoleARN},
		"PrincipalArn":    {role.PrincipalARN},
		"SAMLAssertion":   {assertion},
		"DurationSeconds": {"7200"},
	}
	if !reflect.DeepEqual(received.PostForm, want) {
		t.Errorf("got %v", received.PostForm)
	}
}

func TestReturnsTheKeysWithAnISOExpiration(t *testing.T) {
	for expiration, want := range map[string]string{
		"1800000000":                  "2027-01-15T08:00:00.000Z",
		`"2027-01-15T08:00:00Z"`:      "2027-01-15T08:00:00.000Z",
		`"2027-01-15T10:00:00+02:00"`: "2027-01-15T08:00:00.000Z",
		"1.7675e9":                    "2026-01-04T04:13:20.000Z",
		"1800000000.25":               "2027-01-15T08:00:00.250Z",
	} {
		transport, _ := answering(t, 200, success(expiration))
		got, err := assumeRole(t.Context(), transport, profile, role, assertion)
		if err != nil || got != (Credentials{"id", "secret", "token", want}) {
			t.Errorf("%s: got %+v, %v", expiration, got, err)
		}
	}
}

func TestReportsAnAWSError(t *testing.T) {
	transport, _ := answering(t, 403, `{"Error":{"Code":"AccessDenied","Message":"Not allowed."}}`)
	if got := failure(t, transport); got != "AWS STS: AccessDenied: Not allowed." {
		t.Fatal(got)
	}
}

func TestAddsAHintWhenTheDurationIsTooLong(t *testing.T) {
	transport, _ := answering(t, 400, `{"Error":{"Code":"ValidationError","Message":"The requested DurationSeconds is too long."}}`)
	want := "AWS STS: ValidationError: The requested DurationSeconds is too long.\nLower azure_default_duration_hours for this profile."
	if got := failure(t, transport); got != want {
		t.Fatal(got)
	}
}

func TestReportsTheStatusOfAReplyThatIsNotJSON(t *testing.T) {
	for status, text := range map[int]string{502: "502", 302: "302"} {
		transport, _ := answering(t, status, "<html>Bad gateway</html>")
		if got := failure(t, transport); got != "sts.eu-west-1.amazonaws.com answered HTTP "+text+"." {
			t.Error(got)
		}
	}
}

func TestReportsARefusedConnection(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, network, address)
	}}
	want := regexp.MustCompile(`^Cannot reach sts\.eu-west-1\.amazonaws\.com: .*refused.*\. Check your network or VPN\.$`)
	if got := failure(t, transport); !want.MatchString(got) {
		t.Fatal(got)
	}
}

func TestGivesUpAndStopsWhenInterrupted(t *testing.T) {
	silent := func(stop <-chan struct{}) *http.Transport {
		return &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
			<-stop
			return nil, net.ErrClosed
		}}
	}
	synctest.Test(t, func(t *testing.T) {
		stop := make(chan struct{})
		defer close(stop)
		if got := failure(t, silent(stop)); !strings.Contains(got, "no answer within 15 seconds") {
			t.Error(got)
		}
	})
	interrupted := errors.New("interrupted")
	ctx, cancel := context.WithCancelCause(t.Context())
	stop := make(chan struct{})
	defer close(stop)
	time.AfterFunc(50*time.Millisecond, func() { cancel(interrupted) })
	if _, err := assumeRole(ctx, silent(stop), profile, role, assertion); !errors.Is(err, interrupted) {
		t.Errorf("got %v", err)
	}
}
