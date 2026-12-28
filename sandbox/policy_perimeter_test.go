package sandbox

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

// A public-shaped target identity is mapped only in the test transport to
// a local fixture. No test sends traffic to the real address.
const perimeterFixtureIP = "93.184.216.34"

func dialPerimeterFixture(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host != perimeterFixtureIP {
		return nil, errors.New("unexpected destination in fixture")
	}
	return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort("127.0.0.1", port))
}

func perimeterFixtureAddr(t testing.TB, addr net.Addr) string {
	t.Helper()
	_, port, err := net.SplitHostPort(addr.String())
	if err != nil {
		t.Fatal(err)
	}
	return net.JoinHostPort(perimeterFixtureIP, port)
}

func TestPerimeterProxyChecksEveryDestination(t *testing.T) {
	const public = "93.184.216.34"
	p, err := NewEgressPolicy("perimeter-test", []string{"public.test", "service.local"}, []string{"0.0.0.0/0", "::/0"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "local fixture")
	}))
	t.Cleanup(upstream.Close)
	local := upstream.Listener.Addr().String()
	port := strings.Split(local, ":")[1]
	answers := []netip.Addr{netip.MustParseAddr(public)}
	lookups, dials := 0, 0
	p.Resolver = func(context.Context, string) ([]netip.Addr, error) {
		lookups++
		return answers, nil
	}
	p.Dialer = func(ctx context.Context, network, addr string) (net.Conn, error) {
		dials++
		if addr != net.JoinHostPort(public, port) {
			return nil, errors.New("unexpected destination in fixture")
		}
		return (&net.Dialer{}).DialContext(ctx, network, local)
	}

	proxy := NewEgressProxy(p)
	request := func(host string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "http://"+net.JoinHostPort(host, port)+"/", nil)
		w := httptest.NewRecorder()
		proxy.ServeHTTP(w, r)
		return w
	}
	if w := request("public.test"); w.Code != http.StatusOK || w.Body.String() != "local fixture" {
		t.Fatalf("public control: status %d, body %q", w.Code, w.Body.String())
	}
	if w := request("127.0.0.1"); w.Code != http.StatusForbidden {
		t.Errorf("scoped loopback: status %d, want 403", w.Code)
	}
	if w := request("SERVICE.LOCAL."); w.Code != http.StatusForbidden {
		t.Errorf("scoped internal name: status %d, want 403", w.Code)
	}
	if lookups != 1 {
		t.Errorf("literals or internal names reached DNS; total lookups = %d, want 1", lookups)
	}
	answers = append(answers, netip.MustParseAddr("10.0.0.7"))
	if w := request("public.test"); w.Code != http.StatusForbidden {
		t.Errorf("public name with changed mixed DNS: status %d, want 403", w.Code)
	}
	if dials != 1 {
		t.Errorf("refused destinations reached the dial boundary; total dials = %d, want 1", dials)
	}
}

func TestPerimeterCheckURLDeniesWithoutLeakingSecrets(t *testing.T) {
	p, err := NewEgressPolicy("perimeter-test", []string{"approved.test", "service.internal"}, []string{"10.0.0.0/8"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	const secret = "sentinel-secret"
	p.Resolver = func(context.Context, string) ([]netip.Addr, error) {
		return nil, errors.New(secret)
	}
	for _, tc := range []struct {
		url  string
		want error
	}{
		{"http://user:" + secret + "@10.0.0.7/?token=" + secret, ErrEgressDenied},
		{"http://user:" + secret + "@service.internal/", ErrEgressDenied},
		{"http://user:" + secret + "@approved.test:broken/", ErrEgressDenied},
		{"http://user:" + secret + "@approved.test/", ErrEgressDNS},
	} {
		err := p.CheckURL(t.Context(), tc.url)
		if !errors.Is(err, tc.want) {
			t.Errorf("CheckURL error = %v, want %v", err, tc.want)
		}
		if err != nil && strings.Contains(err.Error(), secret) {
			t.Errorf("CheckURL disclosed a secret: %v", err)
		}
	}
}

func TestPerimeterSOCKSDoesNotDialPrivateServiceEndpoint(t *testing.T) {
	p, err := NewEgressPolicy("perimeter-test", nil, []string{"192.168.10.0/24"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := netip.MustParseAddrPort("192.168.10.1:5037")
	p.ADBEndpoints = []netip.AddrPort{endpoint}
	p.ADBSerial = "fixture-device"
	p.Dialer = func(context.Context, string, string) (net.Conn, error) {
		t.Error("private service endpoint reached the dial boundary")
		return nil, errors.New("unexpected destination in fixture")
	}
	if _, _, err := p.DialPinned(t.Context(), endpoint.Addr().String(), int(endpoint.Port()), "socks5"); !errors.Is(err, ErrEgressDenied) {
		t.Errorf("DialPinned(private service endpoint) = %v, want perimeter denial", err)
	}
}

func TestPerimeterPinnedSocketRechecksLocalAddress(t *testing.T) {
	p, err := NewEgressPolicy("perimeter-test", []string{"origin.test"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.Dialer = func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("local address reached the socket opener")
		return nil, nil
	}
	_, err = p.dialPinnedAddr(t.Context(), "origin.test", 443, netip.MustParseAddr("127.0.0.1"), "https-connect")
	if !errors.Is(err, ErrEgressDenied) {
		t.Fatalf("local address at final dial: got %v", err)
	}
}

func TestPerimeterChecksEveryServiceSocketBeforeSelectingAnAddress(t *testing.T) {
	p, err := NewEgressPolicy("perimeter-test", []string{"origin.test"}, []string{"0.0.0.0/0"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	service := netip.MustParseAddrPort("93.184.216.35:443")
	p.ADBEndpoints = []netip.AddrPort{service}
	p.Resolver = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr(perimeterFixtureIP), service.Addr()}, nil
	}
	p.Dialer = func(context.Context, string, string) (net.Conn, error) {
		t.Error("mixed answer reached the dialer")
		return nil, errors.New("unexpected dial")
	}
	for _, raw := range []string{"https://origin.test/", "wss://origin.test/", "http://origin.test:443/", "https://93.184.216.35/"} {
		if err := p.CheckURL(t.Context(), raw); !errors.Is(err, ErrEgressDenied) {
			t.Errorf("%s: want service denial, got %v", raw, err)
		}
	}
	if _, _, err := p.DialPinned(t.Context(), "origin.test", 443, "https-connect"); !errors.Is(err, ErrEgressDenied) {
		t.Errorf("mixed answer: want service denial, got %v", err)
	}
	if err := p.CheckURL(t.Context(), "http://origin.test/"); err != nil {
		t.Errorf("unreserved port: %v", err)
	}
}
