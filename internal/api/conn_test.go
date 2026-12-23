package api

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cyokozai/pvectl/internal/config"
	"github.com/cyokozai/pvectl/internal/verbose"
)

// tlsPVE is a TLS server that answers GET /version and remembers the
// request headers it saw. httptest's certificate is self-signed and
// valid for 127.0.0.1 and example.com.
type tlsPVE struct {
	*httptest.Server
	mu      sync.Mutex
	headers http.Header
}

func newTLSPVE(t *testing.T) *tlsPVE {
	t.Helper()
	s := &tlsPVE{}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.headers = r.Header.Clone()
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"version":"8.4.1"}}`))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *tlsPVE) seen() http.Header {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.headers
}

// certDER is a certificate as the tests write it to files and pins.
type certDER []byte

func (s *tlsPVE) cert() certDER { return s.Certificate().Raw }

// otherCert is a self-signed certificate for 127.0.0.1 that is not the
// server's. httptest serves one built-in certificate from every TLS
// server, so a second server would not do.
func otherCert(t *testing.T) certDER {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: "other"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:              []string{"example.com"},
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

// caFile writes the certificate as a PEM file.
func (c certDER) caFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ca.pem")
	data := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c})
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// pin is the certificate's SHA-256 fingerprint, written the way
// `openssl x509 -fingerprint -sha256` prints it.
func (c certDER) pin() string {
	sum := sha256.Sum256(c)
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = strings.ToUpper(hex.EncodeToString([]byte{b}))
	}
	return strings.Join(parts, ":")
}

// connect makes one call through New, as pvectl does.
func connect(t *testing.T, node config.Node, log *verbose.Logger) error {
	t.Helper()
	c, err := New(context.Background(), node, config.User{Token: testToken}, Options{Logger: log})
	if err != nil {
		return err
	}
	_, err = c.Raw().Get(context.Background(), "/version")
	return err
}

// handshake makes one request with the TLS config built for node.
func handshake(node config.Node) error {
	cfg, err := buildTLSConfig(node)
	if err != nil {
		return err
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: cfg}}
	resp, err := client.Get(node.Server + "/api2/json/version")
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// The certificate settings reach the API client New makes.
func TestConnectionTLSThroughNew(t *testing.T) {
	srv := newTLSPVE(t)
	if err := connect(t, config.Node{Server: srv.URL, PinnedSHA256: []string{srv.cert().pin()}}, nil); err != nil {
		t.Fatalf("pinned server: %v", err)
	}
	err := connect(t, config.Node{Server: srv.URL, PinnedSHA256: []string{otherCert(t).pin()}}, nil)
	if err == nil || !strings.Contains(err.Error(), "matches no pinnedSHA256") {
		t.Fatalf("err = %v, want a pin mismatch", err)
	}
}

func TestConnectionTLS(t *testing.T) {
	srv := newTLSPVE(t)
	s := srv.cert()
	other := otherCert(t)
	wrongPin := strings.Repeat("00", 32)
	url := srv.URL

	cases := []struct {
		name    string
		node    config.Node
		wantErr string // "" means the call succeeds
	}{
		{"default verification rejects a self-signed server",
			config.Node{Server: url}, "certificate"},
		{"certificate authority accepts its server",
			config.Node{Server: url, CertificateAuthority: s.caFile(t)}, ""},
		{"certificate authority rejects another server",
			config.Node{Server: url, CertificateAuthority: other.caFile(t)}, "certificate"},
		{"server name inside the certificate",
			config.Node{Server: url, CertificateAuthority: s.caFile(t), TLSServerName: "example.com"}, ""},
		{"server name outside the certificate",
			config.Node{Server: url, CertificateAuthority: s.caFile(t), TLSServerName: "pve.invalid"}, "pve.invalid"},
		{"pin alone accepts the pinned self-signed server",
			config.Node{Server: url, PinnedSHA256: []string{wrongPin, s.pin()}}, ""},
		{"pin alone rejects another certificate",
			config.Node{Server: url, PinnedSHA256: []string{other.pin()}}, "matches no pinnedSHA256"},
		{"certificate authority and pin both hold",
			config.Node{Server: url, CertificateAuthority: s.caFile(t), PinnedSHA256: []string{strings.ToLower(strings.ReplaceAll(s.pin(), ":", ""))}}, ""},
		{"certificate authority holds but the pin does not",
			config.Node{Server: url, CertificateAuthority: s.caFile(t), PinnedSHA256: []string{wrongPin}}, "matches no pinnedSHA256"},
		{"pin holds but the certificate authority does not",
			config.Node{Server: url, CertificateAuthority: other.caFile(t), PinnedSHA256: []string{s.pin()}}, "certificate"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// A plain client: the SDK retries a failed handshake for
			// seconds. TestConnectionTLSThroughNew covers the wiring.
			err := handshake(c.node)
			switch {
			case c.wantErr == "" && err != nil:
				t.Fatalf("err = %v, want success", err)
			case c.wantErr != "" && err == nil:
				t.Fatalf("connected, want an error containing %q", c.wantErr)
			case c.wantErr != "" && !strings.Contains(err.Error(), c.wantErr):
				t.Fatalf("err = %v, want it to contain %q", err, c.wantErr)
			}
		})
	}
}

func TestBuildTLSConfigRejectsBadCAFile(t *testing.T) {
	dir := t.TempDir()
	notPEM := filepath.Join(dir, "not.pem")
	if err := os.WriteFile(notPEM, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"missing file": filepath.Join(dir, "missing.pem"),
		"not PEM":      notPEM,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := buildTLSConfig(config.Node{Server: "https://pve:8006", CertificateAuthority: path})
			if err == nil || !strings.Contains(err.Error(), "certificateAuthority") {
				t.Fatalf("err = %v, want a certificateAuthority error", err)
			}
		})
	}
}

func TestConnectionHeaders(t *testing.T) {
	s := newTLSPVE(t)
	t.Setenv("PVECTL_TEST_CF_SECRET", "cf-secret-0123456789")
	secretFile := filepath.Join(t.TempDir(), "id")
	if err := os.WriteFile(secretFile, []byte("abc.access\n"), 0600); err != nil {
		t.Fatal(err)
	}
	node := config.Node{
		Server:       s.URL,
		PinnedSHA256: []string{s.cert().pin()},
		Headers: []config.Header{
			{Name: "CF-Access-Client-Id", ValueFrom: "file:" + secretFile},
			{Name: "CF-Access-Client-Secret", ValueFrom: "env:PVECTL_TEST_CF_SECRET"},
			{Name: "X-Team", Value: "lab"},
		},
	}

	var logs bytes.Buffer
	if err := connect(t, node, verbose.New(8, &logs)); err != nil {
		t.Fatalf("connect: %v", err)
	}
	got := s.seen()
	for name, want := range map[string]string{
		"Cf-Access-Client-Id":     "abc.access",
		"Cf-Access-Client-Secret": "cf-secret-0123456789",
		"X-Team":                  "lab",
	} {
		if v := got.Get(name); v != want {
			t.Errorf("header %s = %q, want %q", name, v, want)
		}
	}
	if got.Get("Authorization") == "" {
		t.Error("the API token was not sent next to the headers")
	}

	// -v 8 prints request headers; header values are credentials.
	out := logs.String()
	if !strings.Contains(out, "CF-Access-Client-Secret") {
		t.Fatalf("the request headers were not logged at -v 8:\n%s", out)
	}
	for _, secret := range []string{"cf-secret-0123456789", "abc.access"} {
		if strings.Contains(out, secret) {
			t.Errorf("header value %q leaked into -v 8 output:\n%s", secret, out)
		}
	}
}

func TestConnectionHeadersRejected(t *testing.T) {
	cases := []struct {
		name    string
		header  config.Header
		wantErr string
	}{
		{"unset environment variable",
			config.Header{Name: "X-A", ValueFrom: "env:PVECTL_TEST_SURELY_UNSET"}, "PVECTL_TEST_SURELY_UNSET"},
		{"comma in a resolved value",
			config.Header{Name: "X-A", ValueFrom: "env:PVECTL_TEST_COMMA"}, "comma"},
		{"line break in a resolved value",
			config.Header{Name: "X-A", ValueFrom: "env:PVECTL_TEST_NEWLINE"}, "line break"},
	}
	t.Setenv("PVECTL_TEST_COMMA", "a,b")
	t.Setenv("PVECTL_TEST_NEWLINE", "a\nX-B: c")
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			node := config.Node{Server: "https://127.0.0.1:1", Headers: []config.Header{c.header}}
			_, err := New(context.Background(), node, config.User{Token: testToken}, Options{})
			if err == nil || !strings.Contains(err.Error(), c.wantErr) || !strings.Contains(err.Error(), "X-A") {
				t.Fatalf("err = %v, want one naming X-A and containing %q", err, c.wantErr)
			}
		})
	}
}

// A short header value is below the logger's literal sweep, so a header
// whose name says it carries a credential is masked by name as well.
func TestRedactHeadersMasksCredentialNames(t *testing.T) {
	h := http.Header{}
	h.Set("CF-Access-Client-Secret", "abc")
	h.Set("X-Api-Key", "k1")
	h.Set("X-Auth-Token", "t1")
	h.Set("Accept", "application/json")
	joined := strings.Join(redactHeaders(h), "\n")
	for _, want := range []string{
		"Cf-Access-Client-Secret: REDACTED",
		"X-Api-Key: REDACTED",
		"X-Auth-Token: REDACTED",
		"Accept: application/json",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q:\n%s", want, joined)
		}
	}
}
