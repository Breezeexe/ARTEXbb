package server

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/norma/llm"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

func postJSON(t *testing.T, h http.HandlerFunc, path string, body map[string]any) map[string]any {
	t.Helper()
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h(rec, req)
	var resp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return resp
}

func dialTestServerForHosts(routes map[string]string, fallback func(ctx context.Context, network, addr string) (net.Conn, error)) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if target, ok := routes[strings.ToLower(addr)]; ok {
			return (&net.Dialer{}).DialContext(ctx, network, target)
		}
		host, _, err := net.SplitHostPort(addr)
		if err == nil {
			if target, ok := routes[strings.ToLower(host)]; ok {
				return (&net.Dialer{}).DialContext(ctx, network, target)
			}
		}
		return fallback(ctx, network, addr)
	}
}

func newTestTLSServer(t *testing.T, dnsNames []string, h http.Handler) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: dnsNames[0]},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              dnsNames,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)

	srv := httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{der},
			PrivateKey:  key,
		}},
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, pool
}

func failDials(t *testing.T, what string) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(_ context.Context, network, addr string) (net.Conn, error) {
		t.Errorf("%s dialed %s %s", what, network, addr)
		return nil, errors.New("dial refused by the test")
	}
}

func failDefaultTransportDials(t *testing.T) {
	orig := http.DefaultTransport
	tr := orig.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DialContext = failDials(t, "a client cloned from http.DefaultTransport")
	http.DefaultTransport = tr
	t.Cleanup(func() { http.DefaultTransport = orig })
}

func llmTestResolver(_ context.Context, host string) ([]netip.Addr, error) {
	switch host {
	case "api.public.example":
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	case "metadata.attacker.example":
		return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
	case "intranet.attacker.example":
		return []netip.Addr{netip.MustParseAddr("10.20.30.40")}, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host}
}

// A protocol fixture, not a product connection: generic harness regressions can
// keep their scripted localhost HTTP responses while injecting llm.Provider at
// the same account-adapter seam. No endpoint from installation config is used.
func fixtureAccountFromHTTP(t *testing.T, s *Server, baseURL, model string) {
	t.Helper()
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() != "127.0.0.1" && u.Hostname() != "::1" {
		t.Fatal("fixture must be localhost")
	}
	p, err := llm.NewProvider(llm.Config{Format: llm.FormatOpenAI, BaseURL: baseURL, Model: model, APIKey: "fixture", MaxRetries: -1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.applyLLM(agent.Config{Format: agent.FormatCodex, AccountProvider: p, Model: model, Stream: false}); err != nil {
		t.Fatal(err)
	}
}
