package enrich

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/sandbox"
)

const probeFixtureIP = "93.184.216.34"

type fixtureEndpoint struct {
	host string
	port int
}

func (e fixtureEndpoint) address() string {
	return net.JoinHostPort(e.host, strconv.Itoa(e.port))
}

func probeFixture(srv *httptest.Server) (string, fixtureEndpoint) {
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	endpoint := fixtureEndpoint{host: probeFixtureIP, port: port}
	return "http://" + endpoint.address(), endpoint
}

// probeFixtureScope records exact host:port approvals in a fixture task, then
// disables prompts. Only the provided socket routes can reach a local listener.
func probeFixtureScope(t *testing.T, routes map[string]string, targets ...fixtureEndpoint) intercept.TargetScope {
	t.Helper()
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		db.SkipPGUnavailable(t, errors.New("set ARTEX_PG_DSN to an isolated test database"))
	}
	d, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	gate := true
	task, err := d.CreateTaskWithOptions("local enrichment fixture", "exercise an explicitly approved local fixture", db.TaskCreateOptions{TargetGate: &gate})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.DeleteTask(task.ID); err != nil {
			t.Errorf("delete enrichment fixture task: %v", err)
		}
	})
	for _, target := range targets {
		kind := "domain"
		if _, err := netip.ParseAddr(target.host); err == nil {
			kind = "ip"
		}
		id, created, err := d.FindOrCreateTargetRequest(db.TargetRequest{
			Scope: db.TargetScopeRef{TaskID: task.ID}, Host: target.host, Port: target.port,
			ToolName: "enrich", Reason: "local enrichment fixture",
			Audit: &db.InterceptAudit{Targets: []db.InterceptTarget{{
				Host: target.host, Port: target.port, Kind: kind, ResolvedIPs: []string{probeFixtureIP},
				Resolver: "local fixture", ResolvedAt: time.Now().UTC(),
			}}},
		})
		if err != nil || !created {
			t.Fatalf("create fixture approval for %s: created=%v err=%v", target.address(), created, err)
		}
		if pin, ok, err := d.ResolveTargetRequest(id, true, "fixture operator", "127.0.0.1"); err != nil || !ok || pin == nil {
			t.Fatalf("approve fixture %s: pin=%v ok=%v err=%v", target.address(), pin, ok, err)
		}
	}
	gate = false
	if _, err := d.UpdateTask(task.ID, db.TaskPatch{TargetGate: &gate}); err != nil {
		t.Fatal(err)
	}

	ic := intercept.New(d)
	ic.SetDerivedExemptions(func() []string { return nil })
	ic.SetResolver(noProbeDNS{})
	ic.SetBaseDialer(func(ctx context.Context, network, addr string) (net.Conn, error) {
		local, ok := routes[addr]
		if !ok {
			return nil, errors.New("unexpected probe fixture destination")
		}
		return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, network, local)
	})
	return intercept.TargetScope{
		TaskID: strconv.FormatInt(task.ID, 10), Enabled: func() bool { return false }, Interceptor: ic,
	}
}

type noProbeDNS struct{}

func (noProbeDNS) Name() string { return "local fixture" }

func (noProbeDNS) LookupIPs(context.Context, string) ([]netip.Addr, error) {
	return nil, errors.New("unexpected probe fixture DNS lookup")
}

// A probe scheduled while ARTEX_SANDBOX=required must use the task egress policy,
// not the recording proxy: loopback, IMDS and RFC1918 are refused even when the
// target name is in scope and resolves there.
func TestSandboxPolicyBlocksInternalProbes(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan struct{}, 4)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted <- struct{}{}
			c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port

	policy, err := sandbox.NewEgressPolicy("t1", []string{"allowed.example"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	policy.Resolver = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	e := New(nil, nil, 1)
	e.SetSandboxPolicy(func(context.Context) *sandbox.EgressPolicy { return policy })
	defer e.Close()

	for _, target := range []string{
		"http://127.0.0.1:" + strconv.Itoa(port) + "/",
		"http://169.254.169.254/",
		"http://10.0.0.1/",
		"http://allowed.example:" + strconv.Itoa(port) + "/",
	} {
		e.doHTTP(context.Background(), target)
	}
	select {
	case <-accepted:
		t.Fatal("a sandboxed probe connected to a forbidden target")
	case <-time.After(100 * time.Millisecond):
	}
}

// The sandbox dialer resolves and pins the target itself: a name in scope that
// answers a private address is refused before any connection, even when the URL
// check is bypassed.
func TestSandboxDialerPinsResolvedAddress(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan struct{}, 1)
	go func() {
		c, err := ln.Accept()
		if err == nil {
			accepted <- struct{}{}
			c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port

	policy, err := sandbox.NewEgressPolicy("t1", []string{"allowed.example"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	policy.Resolver = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	if _, err := sandboxClient(policy).Get("http://allowed.example:" + strconv.Itoa(port) + "/"); err == nil {
		t.Fatal("the sandbox dialer connected to a name resolving to loopback")
	}
	select {
	case <-accepted:
		t.Fatal("the sandbox dialer opened a connection to loopback")
	case <-time.After(100 * time.Millisecond):
	}
}

// A target explicitly inside the task scope CIDRs still probes normally through
// the sandbox transport.
func TestSandboxClientAllowsScopedTarget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	target, approved := probeFixture(srv)
	scope := probeFixtureScope(t, map[string]string{approved.address(): srv.Listener.Addr().String()}, approved)

	policy, err := sandbox.NewEgressPolicy(scope.TaskID, nil, []string{probeFixtureIP}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := intercept.WithTargetScope(t.Context(), scope)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := sandboxClient(policy).Do(req)
	if err != nil {
		t.Fatalf("scoped target refused: %v", err)
	}
	resp.Body.Close()

	// The CIDR permits other ports, but the live approval is for this port only.
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(probeFixtureIP, "1"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := sandboxClient(policy).Do(req); err == nil {
		resp.Body.Close()
		t.Fatal("a different port connected without approval")
	} else if code, _ := intercept.IsTargetBlocked(err); code != "TARGET_NOT_APPROVED" {
		t.Fatalf("different port: %v, want TARGET_NOT_APPROVED", err)
	}
}

// The sandbox policy narrows the target gate, it does not replace it: a target
// inside the sandbox scope is still refused without a target scope, and under a
// scope with no gate, regardless of the interactive prompt setting.
func TestSandboxClientKeepsTargetGate(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
	}))
	defer srv.Close()
	target, _ := probeFixture(srv)

	policy, err := sandbox.NewEgressPolicy("t1", nil, []string{probeFixtureIP}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, ctx := range map[string]context.Context{
		"no target scope": t.Context(),
		"prompts on, no gate": intercept.WithTargetScope(t.Context(), intercept.TargetScope{
			TaskID: "1", Enabled: func() bool { return true },
		}),
		"prompts off, no gate": intercept.WithTargetScope(t.Context(), intercept.TargetScope{
			TaskID: "1", Enabled: func() bool { return false },
		}),
	} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			t.Fatal(err)
		}
		if resp, err := sandboxClient(policy).Do(req); err == nil {
			resp.Body.Close()
			t.Fatalf("%s: the sandbox client skipped the target gate", name)
		} else if code, _ := intercept.IsTargetBlocked(err); code != intercept.TargetGateUnavailable {
			t.Fatalf("%s: error %v, want TARGET_GATE_UNAVAILABLE", name, err)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("the target received %d request(s)", hits.Load())
	}
}

type countingRoundTripper struct{ calls *atomic.Int32 }

func (c countingRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	c.calls.Add(1)
	return nil, errors.New("normal client used")
}

// doHTTP must select the sandbox client when the policy hook is set: the normal
// recording-proxy client would otherwise be used even in required mode.
func TestDoHTTPUsesSandboxClient(t *testing.T) {
	var normalCalls atomic.Int32
	e := New(nil, nil, 1)
	defer e.Close()
	e.client = &http.Client{Transport: countingRoundTripper{calls: &normalCalls}}
	policy, err := sandbox.NewEgressPolicy("t1", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.SetSandboxPolicy(func(context.Context) *sandbox.EgressPolicy { return policy })
	e.doHTTP(context.Background(), "http://127.0.0.1:1/")
	if n := normalCalls.Load(); n != 0 {
		t.Fatalf("doHTTP used the normal client %d time(s) under a sandbox policy", n)
	}
}

// A DNS job takes the decisions a probe of the name takes. While the sandbox is
// required, a gate-approved name outside the task's sandbox egress scope is
// not looked up. Disabling prompts does not authorize an unapproved lookup.
func TestLookupAllowedFollowsSandboxScope(t *testing.T) {
	e := &Engine{}
	for name, ctx := range map[string]context.Context{"nil context": nil, "no target scope": t.Context()} {
		if err := e.lookupAllowed(ctx, "api.lab.test"); err == nil {
			t.Fatalf("%s: the lookup would run", name)
		}
	}
	scope := probeFixtureScope(t, nil,
		fixtureEndpoint{host: "api.lab.test", port: 443},
		fixtureEndpoint{host: "outside.example", port: 443},
	)
	ctx := intercept.WithTargetScope(t.Context(), scope)
	policy, err := sandbox.NewEgressPolicy(scope.TaskID, []string{"lab.test"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.lookupAllowed(ctx, "outside.example"); err != nil {
		t.Fatalf("approved name, sandbox not required: %v, want the lookup to run", err)
	}
	e.SetSandboxPolicy(func(context.Context) *sandbox.EgressPolicy { return policy })
	if err := e.lookupAllowed(ctx, "api.lab.test"); err != nil {
		t.Fatalf("name in the sandbox scope: %v, want the lookup to run", err)
	}
	if err := e.lookupAllowed(ctx, "outside.example"); err == nil {
		t.Fatal("name outside the sandbox scope: the lookup would run")
	}
	if err := e.lookupAllowed(ctx, "unapproved.lab.test"); err == nil {
		t.Fatal("unapproved name inside the sandbox scope: the lookup would run")
	}
}

func TestUnverifiedProxyCannotChooseDestination(t *testing.T) {
	var hits, direct atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		direct.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer origin.Close()
	raw, endpoint := probeFixture(proxy)
	approved, destination := probeFixture(origin)
	scope := probeFixtureScope(t, map[string]string{
		endpoint.address():    proxy.Listener.Addr().String(),
		destination.address(): origin.Listener.Addr().String(),
	}, endpoint, destination)
	client := buildClient(func() string { return raw })
	for _, prompts := range []bool{false, true} {
		scope.Enabled = func() bool { return prompts }
		for _, target := range []string{"http://unapproved.example.test/", approved} {
			req, err := http.NewRequestWithContext(intercept.WithTargetScope(t.Context(), scope), http.MethodGet, target, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if resp != nil {
				resp.Body.Close()
			}
			if err == nil || hits.Load() != 0 || direct.Load() != 0 {
				t.Fatalf("unverified proxy: prompts=%t err=%v proxy=%d direct=%d", prompts, err, hits.Load(), direct.Load())
			}
		}
	}
}
