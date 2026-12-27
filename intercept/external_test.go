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
