package sts

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const childVariable = "ENTRAWS_TEST_STS_CHILD"

// Go reads the proxy variables once per process, so each case runs the test binary
// again. It prints every address it connects to, then the result.
func TestMain(m *testing.M) {
	if os.Getenv(childVariable) == "" {
		os.Exit(m.Run())
	}
	transport := newTransport()
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		fmt.Println("dial", address)
		return new(net.Dialer).DialContext(ctx, network, address)
	}
	keys, err := assumeRole(context.Background(), transport, profile, role, assertion)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(keys.AccessKeyID)
}

// call returns the addresses that the child connected to, and its last line.
func call(t *testing.T, variables ...string) ([]string, string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(strings.ToUpper(entry), "=")
		return strings.HasSuffix(name, "_PROXY") || name == "NODE_EXTRA_CA_CERTS"
	})
	cmd.Env = append(append(cmd.Env, childVariable+"=1"), variables...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, secret := range []string{"proxyuser", "hunter2", "ter2", assertion} {
		if bytes.Contains(out, []byte(secret)) {
			t.Errorf("the output contains %s: %s", secret, out)
		}
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	last := len(lines) - 1
	return lines[:last], lines[last]
}

type proxy struct {
	address string
	target  string
	auth    string
}

// startProxy tunnels to upstream, or refuses when upstream is empty.
func startProxy(t *testing.T, upstream string) *proxy {
	t.Helper()
	p := new(proxy)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.target, p.auth = r.Host, r.Header.Get("Proxy-Authorization")
		if r.Method != http.MethodConnect || upstream == "" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		server, err := net.Dial("tcp", upstream)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = server.Close() }()
		w.WriteHeader(http.StatusOK)
		client, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = client.Close() }()
		go func() { _, _ = io.Copy(server, client) }()
		_, _ = io.Copy(client, server)
	}))
	t.Cleanup(server.Close)
	p.address = server.Listener.Addr().String()
	return p
}

const refused = "Cannot reach sts.eu-west-1.amazonaws.com: the proxy refused the connection with HTTP 502. Check your network or VPN."

func TestTunnelsToSTSAndNamesWhyTheProxyRefused(t *testing.T) {
	for _, scheme := range []string{"http://", ""} {
		p := startProxy(t, "")
		dialled, message := call(t, "HTTPS_PROXY="+scheme+p.address)
		if p.target != "sts.eu-west-1.amazonaws.com:443" || p.auth != "" || message != refused {
			t.Errorf("%q: target %s, auth %s, message %s", scheme, p.target, p.auth, message)
		}
		if !slices.Equal(dialled, []string{"dial " + p.address}) {
			t.Errorf("connected to %v", dialled)
		}
	}
}

func TestSendsTheProxyPasswordToTheProxyNotToTheMessage(t *testing.T) {
	for _, scheme := range []string{"http://", ""} {
		p := startProxy(t, "")
		_, message := call(t, "https_proxy="+scheme+"proxyuser:hunter2%40x@"+p.address)
		want := "Basic " + base64.StdEncoding.EncodeToString([]byte("proxyuser:hunter2@x"))
		if p.auth != want || message != refused {
			t.Errorf("auth %s, message %s", p.auth, message)
		}
	}
}

func TestHidesThePasswordOfAProxyAddressItCannotRead(t *testing.T) {
	for _, bad := range []string{
		"http://proxyuser:hunter2%@127.0.0.1:9",
		"http://proxyuser:hunter2@bad host",
		"http://proxyuser:1234#ter2@127.0.0.1:9",
		"http://proxyuser:1234?ter2@127.0.0.1:9",
		"http://proxyuser:1234/ter2@127.0.0.1:9",
		"proxyuser:hunter2%@127.0.0.1:9",
		"ftp://proxyuser:hunter2@127.0.0.1:9",
		"http://",
	} {
		dialled, message := call(t, "HTTPS_PROXY="+bad)
		if !strings.Contains(message, ": the proxy address is not valid.") {
			t.Errorf("%s: %s", bad, message)
		}
		if len(dialled) > 0 {
			t.Errorf("%s: connected to %v", bad, dialled)
		}
	}
}

func TestDoesNotNameAProxyThatIsDown(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	_, message := call(t, "HTTPS_PROXY=http://proxyuser:hunter2@"+address)
	if !strings.Contains(message, ": cannot connect to the proxy.") || strings.Contains(message, address) {
		t.Fatal(message)
	}
}

func TestTrustsAPrivateCAOnlyWithNodeExtraCACerts(t *testing.T) {
	const host = "sts.eu-west-1.amazonaws.com"
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		DNSNames:              []string{host},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	certificate, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, success("1800000000"))
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{certificate}, PrivateKey: key}}}
	server.StartTLS()
	t.Cleanup(server.Close)
	file := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate}), 0o600); err != nil {
		t.Fatal(err)
	}
	proxyVariable := "HTTPS_PROXY=http://" + startProxy(t, server.Listener.Addr().String()).address

	if _, message := call(t, proxyVariable, "NODE_EXTRA_CA_CERTS="+file); message != "id" {
		t.Errorf("with the CA: %s", message)
	}
	for _, other := range []string{"", file + ".missing"} {
		if _, message := call(t, proxyVariable, "NODE_EXTRA_CA_CERTS="+other); !strings.Contains(message, "certificate") {
			t.Errorf("without the CA: %s", message)
		}
	}
}
