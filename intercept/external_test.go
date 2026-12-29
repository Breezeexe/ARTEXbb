package intercept

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

func TestExternalBoundary(t *testing.T) {
	g, rec := dialGate(t)
	g.store.grants = []db.ScopeEgress{{Kind: "domain", Value: "example.org"}, {Kind: "cidr", Value: "0.0.0.0/0"}}
	g.ic.SetDerivedExemptions(func() []string { return []string{"http://proxy.example.net:3128", "http://localhost:9000"} })
	g.pin("api.example.org", 443, "10.0.0.1")
	g.res.set("api.example.org", "1.1.1.1", "10.0.0.1")
	for _, raw := range []string{"https://api.example.org/", "http://proxy.example.net:3128", "http://localhost:9000",
		"http://0x7f.1:8080/", "http://10.1.2.3/", "http://[::ffff:169.254.169.254]/", "http://metadata.google.internal/"} {
		if v := g.fetch(raw); v.res.Code == "" || v.res.Reason == "" || len(v.reqs) != 0 {
			t.Errorf("expected final refusal for %s, got %+v", raw, v)
		}
	}
	if v := g.check("Bash", `{"command":"echo 8.0.0.0/6"}`); v.res.Code == "" || len(v.reqs) != 0 {
		t.Errorf("partly private prefix was not refused: %+v", v)
	}
	for _, on := range []bool{true, false} {
		g.scope.Enabled = func() bool { return on }
		for _, addr := range []string{"localhost:9000", "127.0.0.1:80", "[2606:4700::1%lo]:443", "bad.example.org..:80", "api.example.org:443", "db.svc.cluster.local:443"} {
			_, err := PinnedDialer("WebFetch", true)(g.ctx(), "tcp", addr)
			if _, blocked := IsTargetBlocked(err); !blocked {
				t.Errorf("gate=%v: %s: missing refusal: %v", on, addr, err)
			}
		}
	}
	if got := rec.calls(); len(got) != 0 {
		t.Errorf("unexpected dial: %v", got)
	}
	if g.res.lookups("db.svc.cluster.local") != 0 || g.res.lookups("localhost") != 0 {
		t.Fatal("looked up an internal name")
	}
}

func TestExternalFreshDial(t *testing.T) {
	g, rec := dialGate(t)
	srv, hits, port := pinnedServer(t, "control")
	rec.route("1.1.1.1:"+port, srv.Listener.Addr().String())
	g.store.grants = []db.ScopeEgress{{Kind: "domain", Value: "example.org"}}
	g.res.set("api.example.org", "1.1.1.1")
	url := "http://api.example.org:" + port + "/"
	if body, err := get(g.ctx(), pinnedClient(true), url); err != nil || body != "control" {
		t.Fatalf("positive control: %q, %v", body, err)
	}
	g.res.set("api.example.org", "127.0.0.1")
	if _, err := get(g.ctx(), pinnedClient(true), url); err == nil {
		t.Error("followed DNS change")
	}
	if got := rec.calls(); !slices.Equal(got, []string{"1.1.1.1:" + port}) || hits.Load() != 1 {
		t.Errorf("dials=%v hits=%d; only positive control should connect", got, hits.Load())
	}
}

func TestExternalDenialRedacted(t *testing.T) {
	g := newGate(t)
	g.store.grants = []db.ScopeEgress{{Kind: "domain", Value: "example.org"}}
	g.res.errs["api.example.org"] = errors.New("resolver detail SECRET")
	if err := hop(g.ctx(), "https://api.example.org/?token=SECRET", "https://user:SECRET@origin.example.org/?token=SECRET"); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("redirect refusal: %v", err)
	}
	if len(g.store.logged) != 1 || strings.Contains(string(g.store.logged[0].ToolInput), "SECRET") || strings.Contains(g.store.logged[0].Reason, "SECRET") {
		t.Error("missing or unsafe denied audit row")
	}
}

func TestExternalLookupDenialRedactsInventoryErrors(t *testing.T) {
	for _, read := range []string{"BlockRules", "Exemptions", "EgressGrants", "ScopePins"} {
		t.Run(read, func(t *testing.T) {
			g := newGate(t)
			g.store.fail[read] = errors.New("storage detail SECRET")
			err := LookupAllowed(g.ctx(), "origin.example.test")
			if err == nil || !strings.Contains(err.Error(), TargetGateUnavailable) || strings.Contains(err.Error(), "SECRET") {
				t.Error("expected a redacted lookup refusal")
			}
			if g.res.total() != 0 {
				t.Error("unavailable inventory reached the resolver")
			}
		})
	}
}

func TestExternalUnscoped(t *testing.T) {
	g, rec := dialGate(t)
	g.res.set("api.example.org", "127.0.0.1", "1.1.1.1")
	ctx := context.Background()
	if _, err := g.ic.DialSOCKS5(ctx, "tcp", "api.example.org:80"); err == nil {
		t.Error("SOCKS accepted mixed DNS")
	}
	if _, err := g.ic.ResolveUDP4(ctx, "api.example.org:80"); err == nil {
		t.Error("UDP accepted mixed DNS")
	}
	ctx = WithSandboxIdentity(g.ctx(), "api.example.org", netip.MustParseAddr("10.0.0.1"))
	g.pin("api.example.org", 80, "10.0.0.1")
	PinnedDialerVia("Browser", true, rec.dial)(ctx, "tcp", net.JoinHostPort("10.0.0.1", "80"))
	if got := rec.calls(); len(got) != 0 {
		t.Errorf("unexpected dial: %v", got)
	}
}

func TestExternalServiceAddressIsReserved(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		g, rec := dialGate(t)
		g.scope.Enabled = func() bool { return enabled }
		g.ic.SetDerivedExemptions(func() []string { return []string{"https://gateway.example.org/v1"} })
		g.res.set("gateway.example.org", "93.184.216.25")
		g.pin("93.184.216.25", 443, "93.184.216.25")
		g.res.set("alias.example.org", "93.184.216.25")
		g.store.grants = []db.ScopeEgress{{Kind: "domain", Value: "example.org"}}
		for _, addr := range []string{"alias.example.org:443", "93.184.216.25:443"} {
			_, err := PinnedDialer("WebFetch", true)(g.ctx(), "tcp", addr)
			if code, ok := IsTargetBlocked(err); !ok || code != TargetNonPublic {
				t.Errorf("approval=%v %s: %v", enabled, addr, err)
			}
		}
		if len(rec.calls()) != 0 {
			t.Errorf("approval=%v: opened a reserved service address", enabled)
		}
	}
}

func TestExternalServiceInventoryFailure(t *testing.T) {
	g, rec := dialGate(t)
	g.ic.SetServiceEndpoints(func() ([]string, error) { return nil, errors.New("SECRET") })
	for _, enabled := range []bool{false, true} {
		g.scope.Enabled = func() bool { return enabled }
		_, err := PinnedDialer("WebFetch", true)(g.ctx(), "tcp", "93.184.216.25:443")
		if code, ok := IsTargetBlocked(err); !ok || code != TargetGateUnavailable || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("inventory failure when approvals enabled=%v: %v", enabled, err)
		}
	}
	if len(rec.calls()) != 0 {
		t.Error("opened a connection without the service inventory")
	}
}

func TestExternalScopedTransportNeedsServiceGateWithApprovalsOff(t *testing.T) {
	ctx := WithTargetScope(t.Context(), TargetScope{TaskID: "7", Enabled: func() bool { return false }})
	const socket = "93.184.216.5:443"
	rec := newDialRecorder()
	_, tcpErr := PinnedDialerVia("WebFetch", true, rec.dial)(ctx, "tcp", socket)
	addr, udpErr := PinnedUDP4Resolver("udp", true)(ctx, socket)
	for _, err := range []error{tcpErr, udpErr} {
		if code, ok := IsTargetBlocked(err); !ok || code != TargetGateUnavailable {
			t.Errorf("missing gate: want an unavailable decision, got %v", err)
		}
	}
	if len(rec.calls()) != 0 || addr != nil {
		t.Errorf("missing gate: TCP attempts=%v UDP destination=%v", rec.calls(), addr)
	}
}

func TestExternalScopedDialRequiresInventoryProvider(t *testing.T) {
	const ip = "93.184.216.5"
	for _, enabled := range []bool{false, true} {
		g, rec := dialGate(t)
		g.scope.Enabled = func() bool { return enabled }
		g.pin(ip, 443, ip)
		g.ic.SetServiceEndpoints(nil)
		_, tcpErr := PinnedDialer("WebFetch", true)(g.ctx(), "tcp", ip+":443")
		addr, udpErr := PinnedUDP4Resolver("udp", true)(g.ctx(), ip+":443")
		for _, err := range []error{tcpErr, udpErr} {
			if code, ok := IsTargetBlocked(err); !ok || code != TargetGateUnavailable {
				t.Errorf("approvals=%t: missing inventory provider: %v", enabled, err)
			}
		}
		if len(rec.calls()) != 0 || addr != nil {
			t.Errorf("missing inventory: TCP attempts=%v UDP destination=%v", rec.calls(), addr)
		}
		g.ic.SetDerivedExemptions(func() []string { return nil })
		if addr, err := PinnedUDP4Resolver("udp", true)(g.ctx(), ip+":443"); err != nil || addr == nil || addr.String() != ip+":443" {
			t.Errorf("explicit empty inventory: got %v, %v", addr, err)
		}
	}
}

func TestExternalServiceCheckUsesCurrentInventory(t *testing.T) {
	g := newGate(t)
	answers := []netip.Addr{netip.MustParseAddr("93.184.216.5"), netip.MustParseAddr("::ffff:93.184.216.25")}
	const alias = "alias.example.org:443"
	check := func(hostport string, denied bool) {
		t.Helper()
		err := g.ic.CheckServiceDestination(t.Context(), hostport, answers)
		if (err != nil) != denied || (err != nil && strings.Contains(err.Error(), "SECRET")) {
			t.Errorf("%s: got %v; want denied=%t without secrets", hostport, err, denied)
		}
	}
	g.ic.SetServiceEndpoints(nil)
	check(alias, true) // no inventory provider
	g.ic.SetDerivedExemptions(func() []string { return []string{"https://gateway.example.org/v1"} })
	g.res.set("gateway.example.org", "93.184.216.9")
	check(alias, false)
	check("gateway.example.org:443", true)
	g.res.set("gateway.example.org", "93.184.216.25")
	check(alias, true)
	check("alias.example.org:8443", false)
	g.ic.SetServiceEndpoints(func() ([]string, error) { return nil, errors.New("SECRET") })
	check(alias, true)
}

func TestExternalTaskEndpointRequiresApprovedPins(t *testing.T) {
	g := newGate(t)
	const host = "connector.example.test"
	answers := []netip.Addr{netip.MustParseAddr("93.184.216.5")}
	missing := TargetScope{TaskID: "7", Interceptor: New(nil)}
	missing.Interceptor.SetDerivedExemptions(func() []string { return nil })
	if missing.AllowsPinnedDestination(t.Context(), "MCP", host+":443", answers) {
		t.Fatal("unavailable task store approved a destination")
	}
	approved := func() bool {
		return g.scope.AllowsPinnedDestination(t.Context(), "MCP", host+":443", answers)
	}
	if approved() {
		t.Fatal("unapproved service accepted")
	}
	g.pin(host, 443, answers[0].String())
	if !approved() {
		t.Fatal("approved control was denied")
	}
	answers = append(answers, netip.MustParseAddr("93.184.216.6"))
	if approved() {
		t.Fatal("additional unapproved answer accepted")
	}
	if g.res.total() != 0 {
		t.Fatal("pinned destination was re-resolved")
	}
}

func TestExternalMalformedDialRedacted(t *testing.T) {
	g, rec := dialGate(t)
	const addr = "api.example.org:SECRET"
	_, directErr := PinnedDialerDirectAt("http tool")(g.ctx(), "tcp", "user:SECRET@api.example.org:443", "")
	if code, ok := IsTargetBlocked(directErr); !ok || code != TargetGateUnavailable || strings.Contains(directErr.Error(), "SECRET") {
		t.Errorf("missing pin exposed a malformed address: %v", directErr)
	}
	for _, ctx := range []context.Context{g.ctx(), context.Background()} {
		_, tcpErr := g.ic.DialSOCKS5(ctx, "tcp", addr)
		_, udpErr := g.ic.ResolveUDP4(ctx, addr)
		for _, err := range []error{tcpErr, udpErr} {
			if code, ok := IsTargetBlocked(err); !ok || code != TargetGateUnavailable || strings.Contains(err.Error(), "SECRET") {
				t.Errorf("want redacted malformed destination refusal, got %v", err)
			}
		}
	}
	for _, log := range g.store.logged {
		if strings.Contains(log.Reason, "SECRET") || strings.Contains(string(log.ToolInput), "SECRET") {
			t.Error("malformed destination leaked to denial log")
		}
	}
	if len(rec.calls()) != 0 {
		t.Error("malformed destination reached the dialer")
	}
}

func TestExternalSocketSelectionRefusesLocal(t *testing.T) {
	g, rec := dialGate(t)
	ips := []string{"127.0.0.1"}
	target := Target{Host: ips[0], Port: 443, Kind: TargetIP}
	_, tcpErr := g.ic.dialCompared(t.Context(), "tcp", target, ips, "", rec.dial)
	addr, udpErr := g.ic.firstIPv4UDPAddr(t.Context(), target, ips)
	if len(rec.calls()) != 0 || addr != nil {
		t.Errorf("local socket selection: dials=%v UDP=%v", rec.calls(), addr)
	}
	for _, err := range []error{tcpErr, udpErr} {
		if code, ok := IsTargetBlocked(err); !ok || code != TargetNonPublic {
			t.Errorf("want a final non-public refusal, got %v", err)
		}
	}
}

func TestExternalReservationChangedWhileRecordingApproval(t *testing.T) {
	const host, ip = "reserved.example.test", "93.184.216.5"
	for _, protocol := range []string{"tcp", "udp"} {
		t.Run(protocol, func(t *testing.T) {
			g, rec := dialGate(t)
			g.res.set(host, ip)
			g.pin(host, 443, ip)
			g.ic.SetDerivedExemptions(func() []string {
				// The service became active while the gate recorded the pin use.
				if len(g.store.outcomes()) == 0 {
					return nil
				}
				return []string{"https://" + ip}
			})
			var err error
			if protocol == "tcp" {
				_, err = PinnedDialer("test", true)(g.ctx(), "tcp", host+":443")
			} else {
				var addr *net.UDPAddr
				addr, err = PinnedUDP4Resolver("test", true)(g.ctx(), host+":443")
				if addr != nil {
					t.Errorf("returned reserved UDP socket %v", addr)
				}
			}
			if code, ok := IsTargetBlocked(err); !ok || code != TargetNonPublic || len(rec.calls()) != 0 {
				t.Fatalf("want refusal before first attempt; got error=%v attempts=%v", err, rec.calls())
			}
		})
	}
}

func TestExternalFallbackRechecksServiceReservations(t *testing.T) {
	for _, mode := range []string{"pinned", "approval off", "SOCKS"} {
		t.Run(mode, func(t *testing.T) {
			g, rec := dialGate(t)
			const name = "origin.example.test"
			const first, next = "93.184.216.5", "93.184.216.6"
			g.res.set(name, first, next)
			g.pin(name, 443, first, next)
			g.scope.Enabled = func() bool { return mode == "pinned" }
			g.ic.SetDerivedExemptions(func() []string { return nil })
			g.ic.SetBaseDialer(func(ctx context.Context, network, addr string) (net.Conn, error) {
				// The first attempt failed while a service was being configured.
				g.ic.SetDerivedExemptions(func() []string { return []string{"https://user:SECRET@" + next} })
				return rec.dial(ctx, network, addr)
			})
			dial := PinnedDialer("WebFetch", true)
			if mode == "SOCKS" {
				dial = g.ic.DialSOCKS5
			}
			_, err := dial(g.ctx(), "tcp", name+":443")
			if code, ok := IsTargetBlocked(err); !ok || code != TargetNonPublic || strings.Contains(err.Error(), "SECRET") {
				t.Errorf("want redacted service denial, got %v", err)
			}
			if got := rec.calls(); !slices.Equal(got, []string{first + ":443"}) {
				t.Errorf("dialled %v, want only the initial attempt", got)
			}
		})
	}
}

func TestExternalReservationChangedDuringResolution(t *testing.T) {
	const name = "origin.example.test"
	const ip = "93.184.216.5"
	for _, mode := range []string{"pinned TCP", "pinned UDP", "approval off TCP", "approval off UDP"} {
		t.Run(mode, func(t *testing.T) {
			g, rec := dialGate(t)
			g.scope.Enabled = func() bool { return strings.HasPrefix(mode, "pinned") }
			g.res.set(name, ip)
			g.pin(name, 443, ip)
			g.ic.SetDerivedExemptions(func() []string {
				if g.res.lookups(name) == 0 {
					return nil
				}
				return []string{"https://user:SECRET@" + ip}
			})
			var err error
			if strings.HasSuffix(mode, "UDP") {
				var addr *net.UDPAddr
				addr, err = PinnedUDP4Resolver("udp", true)(g.ctx(), name+":443")
				if addr != nil {
					t.Errorf("returned reserved UDP socket %v", addr)
				}
			} else {
				_, err = PinnedDialer("WebFetch", true)(g.ctx(), "tcp", name+":443")
			}
			if code, ok := IsTargetBlocked(err); !ok || code != TargetNonPublic || strings.Contains(err.Error(), "SECRET") {
				t.Errorf("want redacted service denial, got %v", err)
			}
			if got := rec.calls(); len(got) != 0 {
				t.Errorf("opened a reserved socket: %v", got)
			}
		})
	}
}

// Switching off approval prompts must never grant a connection. In particular,
// the client cannot consult DNS for an unapproved name to decide if it is safe.
func TestExternalRequiresApprovalWithoutPrompts(t *testing.T) {
	const host, ip = "unapproved.example.test", "93.184.216.5"
	for _, mode := range []string{"off", "missing switch", "no scope", "no store"} {
		t.Run(mode, func(t *testing.T) {
			g, rec := dialGate(t)
			g.res.set(host, ip)
			g.scope.Enabled = func() bool { return false }
			switch mode {
			case "missing switch":
				g.scope.Enabled = nil
			case "no store":
				g.ic.targets = dbTargetStore{}
			}
			ctx := g.ctx()
			if mode == "no scope" {
				ctx = t.Context()
			}
			for _, address := range []string{ip + ":443", host + ":443"} {
				_, tcp := PinnedDialerVia("WebFetch", false, rec.dial)(ctx, "tcp", address)
				_, socks := g.ic.DialSOCKS5(ctx, "tcp", address)
				udp, udpErr := PinnedUDP4Resolver("socks5-udp", false)(ctx, address)
				dst, err := g.ic.ResolveUDP4(ctx, address)
				if udp != nil || dst != nil {
					t.Errorf("returned unapproved UDP destination: %v, %v", udp, dst)
				}
				for _, e := range []error{tcp, socks, udpErr, err} {
					if _, blocked := IsTargetBlocked(e); !blocked {
						t.Errorf("missing refusal for %s: %v", address, e)
					}
				}
			}
			if err := LookupAllowed(ctx, host); err == nil {
				t.Error("unapproved lookup allowed")
			}
			if err := hop(ctx, "https://"+host+"/?token=SECRET", appURL); err == nil || strings.Contains(err.Error(), "SECRET") {
				t.Errorf("missing or unsafe redirect refusal: %v", err)
			}
			if g.res.total() != 0 || len(rec.calls()) != 0 {
				t.Fatalf("unapproved action reached DNS %d times or dialled %v", g.res.total(), rec.calls())
			}
		})
	}
}

func TestExternalFallbackRequiresCurrentPin(t *testing.T) {
	g, rec := dialGate(t)
	const name, first, next = "retry.example.test", "93.184.216.5", "93.184.216.6"
	g.res.set(name, first, next)
	g.pin(name, 443, first, next)
	open := func(ctx context.Context, network, address string) (net.Conn, error) {
		g.store.revoke(name, 443)
		return rec.dial(ctx, network, address)
	}
	_, err := PinnedDialerVia("Browser", true, open)(g.ctx(), "tcp", name+":443")
	if _, blocked := IsTargetBlocked(err); !blocked || !slices.Equal(rec.calls(), []string{first + ":443"}) || g.res.total() != 1 {
		t.Fatalf("revoked during first attempt: err=%v attempts=%v lookups=%d", err, rec.calls(), g.res.total())
	}
}

func TestExternalSandboxDecisionBindsCompleteAnswerAndSocket(t *testing.T) {
	g, rec := dialGate(t)
	const host, first, other = "sandbox.example.test", "93.184.216.5", "93.184.216.6"
	g.scope.Enabled = func() bool { return false }
	g.pin(host, 443, first, other)
	g.pin(first, 443, first)
	g.pin(host, 80, first, other)
	g.pin(other, 443, other)
	ips := []netip.Addr{netip.MustParseAddr(first), netip.MustParseAddr(other)}
	pinned := func(answers []netip.Addr) context.Context {
		return WithSandboxDestination(g.ctx(), host, 443, ips[1], answers)
	}
	dial := PinnedDialer("test", true)
	for _, address := range []string{first + ":443", other + ":80"} {
		if _, err := dial(pinned(ips), "tcp", address); err == nil {
			t.Errorf("accepted changed socket: %s", address)
		}
	}
	for _, extra := range []netip.Addr{{}, netip.MustParseAddr("93.184.216.7"), netip.MustParseAddr("2606:4700::1%lo")} {
		if _, err := dial(pinned(append(ips, extra)), "tcp", other+":443"); err == nil {
			t.Errorf("accepted answer containing %v", extra)
		}
	}
	if len(rec.calls()) != 0 {
		t.Fatalf("mismatched destination reached the dialer: %v", rec.calls())
	}
	_, _ = dial(pinned(ips), "tcp", other+":443")
	if !slices.Equal(rec.calls(), []string{other + ":443"}) || g.res.total() != 0 {
		t.Fatalf("expected exactly the selected socket, got dials %v, DNS lookups %d", rec.calls(), g.res.total())
	}
}

type revokingResolver struct {
	*fakeResolver
	store *fakeStore
}

func (r revokingResolver) LookupIPs(ctx context.Context, host string) ([]netip.Addr, error) {
	r.store.grants = nil
	return r.fakeResolver.LookupIPs(ctx, host)
}

func TestExternalRevokedDuringDNS(t *testing.T) {
	const host, ip = "revoked.example.test", "93.184.216.5"
	for _, proto := range []string{"tcp", "udp"} {
		t.Run(proto, func(t *testing.T) {
			g, rec := dialGate(t)
			g.store.grants = []db.ScopeEgress{{Kind: "domain", Value: host}}
			g.res.set(host, ip)
			g.ic.SetResolver(revokingResolver{g.res, g.store})
			var err error
			var addr *net.UDPAddr
			if proto == "tcp" {
				_, err = PinnedDialer("test", true)(g.ctx(), "tcp", host+":443")
			} else {
				addr, err = PinnedUDP4Resolver("test", true)(g.ctx(), host+":443")
			}
			if _, blocked := IsTargetBlocked(err); !blocked || len(rec.calls()) != 0 || addr != nil || g.res.total() != 1 {
				t.Fatalf("revoked during DNS: err=%v attempts=%v udp=%v lookups=%d", err, rec.calls(), addr, g.res.total())
			}
		})
	}
}

func TestExternalRejectsIndeterminateApproval(t *testing.T) {
	g, rec := dialGate(t)
	const ip = "93.184.216.5"
	g.pin(ip, 443, ip)
	if g.scope.AllowsPinnedDestination(g.ctx(), "test", ip+":443", []netip.Addr{netip.MustParseAddr("::ffff:93.184.216.5%lo")}) {
		t.Error("zoned mapped address was treated as a confirmed destination")
	}
	g.scope.PolicyCheck = func(context.Context) error { return errors.New("db: SECRET") }
	_, err := PinnedDialer("test", true)(g.ctx(), "tcp", ip+":443")
	if err == nil || strings.Contains(err.Error(), "SECRET") || len(rec.calls()) != 0 {
		t.Fatalf("want redacted denial with zero calls: err=%v, calls=%v", err, rec.calls())
	}
}

func TestExternalRevokedDuringServiceLookup(t *testing.T) {
	g, _ := dialGate(t)
	const host = "origin.example.test"
	g.store.grants = []db.ScopeEgress{{Kind: "domain", Value: host}}
	g.ic.SetDerivedExemptions(func() []string { return []string{"https://gateway.example.test"} })
	g.res.set("gateway.example.test", "93.184.216.25")
	g.ic.SetResolver(revokingResolver{g.res, g.store})
	err := g.scope.CheckPinnedDestination(g.ctx(), "test", host+":443", []netip.Addr{netip.MustParseAddr("93.184.216.5")})
	if _, blocked := IsTargetBlocked(err); !blocked || g.res.lookups(host) != 0 || g.res.lookups("gateway.example.test") == 0 {
		t.Fatalf("grant revoked during service lookup: err=%v lookups=%d", err, g.res.total())
	}
}
