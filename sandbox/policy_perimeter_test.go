package sandbox

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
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

	approved := true
	checks := 0
	p.TargetCheck = func(_ context.Context, address string, ips []netip.Addr) error {
		checks++
		if address != net.JoinHostPort("public.test", port) || !slices.Equal(ips, answers) {
			t.Errorf("unexpected gate request %q %v", address, ips)
		}
		if !approved {
			return errors.New("db: SECRET")
		}
		return nil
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
	// Same proxy and policy, same public answer, but the live decision
	// changed. Neither the old scope nor a service veto may authorize it.
	answers = answers[:1]
	approved = false
	if w := request("public.test"); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "SECRET") {
		t.Errorf("stale authorization: %d %q", w.Code, w.Body.String())
	}
	if checks != 2 || lookups != 3 {
		t.Errorf("gate calls=%d, lookups=%d; want 2 and 3", checks, lookups)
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

func TestPerimeterCheckAddressesPreservesValidatedDNSAnswers(t *testing.T) {
	p, err := NewEgressPolicy("perimeter-test", []string{"origin.test"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	v6 := netip.MustParseAddr("2606:4700::34")
	v4 := netip.MustParseAddr(perimeterFixtureIP)
	calls := 0
	p.Resolver = func(_ context.Context, host string) ([]netip.Addr, error) {
		calls++
		if host != "origin.test" || calls != 1 {
			t.Errorf("unexpected lookup %d for %q", calls, host)
		}
		return []netip.Addr{v6, netip.MustParseAddr("::ffff:93.184.216.34")}, nil
	}
	p.Dialer = func(context.Context, string, string) (net.Conn, error) {
		t.Error("CheckAddresses reached the socket opener")
		return nil, errors.New("unexpected dial")
	}

	selected, answers, err := p.CheckAddresses(t.Context(), "origin.test", 443, "https")
	if err != nil || selected != v4 || !slices.Equal(answers, []netip.Addr{v6, v4}) || calls != 1 {
		t.Fatalf("CheckAddresses = %s, %v, %v after %d lookups; want %s and both validated addresses from one lookup", selected, answers, err, calls, v4)
	}
}

func TestPerimeterCheckAddressesRefusesWholeAnswerSet(t *testing.T) {
	tests := []struct {
		name        string
		second      string
		reserved    bool
		resolverErr error
		wantErr     error
	}{
		{name: "private DNS answer", second: "fd00::7", wantErr: ErrEgressDenied},
		{name: "reserved socket", second: "93.184.216.35", reserved: true, wantErr: ErrEgressDenied},
		{name: "partial DNS result", resolverErr: errors.New("fixture resolver secret"), wantErr: ErrEgressDNS},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := NewEgressPolicy("perimeter-test", []string{"origin.test"}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			answers := []netip.Addr{netip.MustParseAddr(perimeterFixtureIP)}
			if tt.second != "" {
				answers = append(answers, netip.MustParseAddr(tt.second))
			}
			if tt.reserved {
				p.ADBEndpoints = []netip.AddrPort{netip.AddrPortFrom(answers[1], 443)}
			}
			p.Resolver = func(context.Context, string) ([]netip.Addr, error) {
				return answers, tt.resolverErr
			}
			selected, validated, err := p.CheckAddresses(t.Context(), "origin.test", 443, "https")
			if !errors.Is(err, tt.wantErr) || selected.IsValid() || len(validated) != 0 {
				t.Fatalf("CheckAddresses = %s, %v, %v; want no usable address and %v", selected, validated, err, tt.wantErr)
			}
			if strings.Contains(err.Error(), "fixture resolver secret") {
				t.Fatal("CheckAddresses exposed a resolver error that could contain secrets")
			}
		})
	}
}

func TestPerimeterDecisionMustMatchTheWholeAnswer(t *testing.T) {
	p, err := NewEgressPolicy("fixture", []string{"origin.test"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.Resolver = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr(perimeterFixtureIP), netip.MustParseAddr("93.184.216.35")}, nil
	}
	var checked, attempts int
	p.TargetCheck = func(_ context.Context, _ string, ips []netip.Addr) error {
		checked++
		// A decision on a different answer is not approval for this socket.
		ips[1] = netip.MustParseAddr("93.184.216.36")
		return nil
	}
	p.Dialer = func(context.Context, string, string) (net.Conn, error) {
		attempts++
		return nil, errors.New("unexpected fixture dial")
	}
	_, _, err = p.DialPinned(t.Context(), "origin.test", 443, "https")
	if !errors.Is(err, ErrEgressDenied) || checked != 1 || attempts != 0 {
		t.Fatalf("mismatched decision: err=%v checks=%d dials=%d", err, checked, attempts)
	}
}

func TestPerimeterSnapshotAndServiceCheckAreNotApproval(t *testing.T) {
	p, err := NewEgressPolicy("fixture", []string{"origin.test"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var lookups, attempts int
	p.Resolver = func(context.Context, string) ([]netip.Addr, error) {
		lookups++
		return []netip.Addr{netip.MustParseAddr(perimeterFixtureIP)}, nil
	}
	p.ServiceCheck = func(context.Context, string, []netip.Addr) error { return nil }
	p.Dialer = func(context.Context, string, string) (net.Conn, error) {
		attempts++
		return nil, errors.New("unexpected fixture dial")
	}
	proxy := NewEgressProxy(p)
	for _, capture := range []*CaptureChain{nil, {Upstream: "recorder.test:80", Dial: p.Dialer}} {
		proxy.Capture = capture
		for _, method := range []string{http.MethodGet, http.MethodConnect} {
			r := httptest.NewRequest(method, "http://origin.test/", nil)
			r.Host = "origin.test:80"
			w := httptest.NewRecorder()
			proxy.ServeHTTP(w, r)
			if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Target Gate") {
				t.Errorf("%s without a current approval: %d %q", method, w.Code, w.Body.String())
			}
		}
	}
	if _, _, err := p.DialPinned(t.Context(), "origin.test", 80, "socks5"); !errors.Is(err, ErrEgressDenied) {
		t.Errorf("SOCKS without a current approval: %v", err)
	}
	if lookups != 0 || attempts != 0 {
		t.Errorf("snapshot authorized %d lookups and %d connections", lookups, attempts)
	}
}

func TestPerimeterRedirectChecksOneAnswerPerConnection(t *testing.T) {
	p, err := NewEgressPolicy("fixture", []string{"origin.test"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	lookups := 0
	p.Resolver = func(context.Context, string) ([]netip.Addr, error) {
		lookups++
		ip := perimeterFixtureIP
		if lookups > 1 {
			ip = "127.0.0.1"
		}
		return []netip.Addr{netip.MustParseAddr(ip)}, nil
	}
	req := httptest.NewRequest(http.MethodGet, "https://origin.test/path", nil)
	if err := p.CheckRedirect(req); err != nil {
		t.Fatal(err)
	}
	pins := RedirectAnswers(req.Context(), "origin.test", 443)
	if len(pins) != 1 || pins[0].String() != perimeterFixtureIP || len(RedirectAnswers(req.Context(), "origin.test", 80)) != 0 {
		t.Fatalf("unexpected redirect binding: %v", pins)
	}
	if ip, err := p.Check(req.Context(), "origin.test", 443, "http"); err != nil || ip != pins[0] || lookups != 1 {
		t.Fatalf("first redirect connection: %v %v lookups=%d", ip, err, lookups)
	}
	if _, err := p.Check(req.Context(), "origin.test", 443, "http"); !errors.Is(err, ErrEgressDenied) || lookups != 2 {
		t.Fatalf("replayed a stale approval: %v lookups=%d", err, lookups)
	}
}
