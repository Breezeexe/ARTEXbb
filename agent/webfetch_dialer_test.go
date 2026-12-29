package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/guard"
	"github.com/Autumn-27/artex/intercept"
)

// Step 2.1: the WebFetch tool of every agent kind connects through the pinned
// dialer. In a gated scope it reaches a target only at an address a pin holds.

// tableResolver answers from a table and counts the lookups.
type tableResolver struct {
	mu      sync.Mutex
	answers map[string][]string
	n       int
}

func newTableResolver() *tableResolver { return &tableResolver{answers: map[string][]string{}} }

func (r *tableResolver) Name() string { return "table" }

func (r *tableResolver) LookupIPs(_ context.Context, host string) ([]netip.Addr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.n++
	var out []netip.Addr
	for _, ip := range r.answers[host] {
		out = append(out, netip.MustParseAddr(ip))
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no answer for %s", host)
	}
	return out, nil
}

func (r *tableResolver) set(host string, ips ...string) {
	r.mu.Lock()
	r.answers[host] = ips
	r.mu.Unlock()
}

func (r *tableResolver) lookups() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.n
}

// testDialer is the base dialer of the gate in these tests: it records every
// address, opens only the exact test routes to local listeners, and refuses
// the rest.
type testDialer struct {
	mu     sync.Mutex
	routes map[string]string
	dialed []string
}

func newTestDialer() *testDialer { return &testDialer{routes: map[string]string{}} }

func (d *testDialer) route(addr, to string) {
	d.mu.Lock()
	d.routes[addr] = to
	d.mu.Unlock()
}

func (d *testDialer) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	d.mu.Lock()
	d.dialed = append(d.dialed, addr)
	to, ok := d.routes[addr]
	d.mu.Unlock()
	if !ok {
		return nil, &net.OpError{Op: "dial", Net: network, Err: errors.New("no route in the test dialer")}
	}
	return (&net.Dialer{}).DialContext(ctx, network, to)
}

func (d *testDialer) calls() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.dialed)
}

// dialFixture is a gated scope on task taskID whose gate resolves through a
// table and dials through a testDialer.
func dialFixture(t *testing.T, d *db.DB, taskID string) (intercept.TargetScope, *tableResolver, *testDialer) {
	t.Helper()
	scope := gatedScope(t, d, taskID)
	res, dialer := newTableResolver(), newTestDialer()
	scope.Interceptor.SetResolver(res)
	scope.Interceptor.SetBaseDialer(dialer.dial)
	return scope, res, dialer
}

// listener is an HTTP server that counts its requests; port is its port.
func listener(t *testing.T, body string) (addr, port string, hits *atomic.Int64) {
	t.Helper()
	hits = &atomic.Int64{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	addr = srv.Listener.Addr().String()
	_, port, _ = net.SplitHostPort(addr)
	return addr, port, hits
}

// runAgentKind runs one scripted WebFetch call with the agent kind on ctx.
func runAgentKind(t *testing.T, kind string, f hookReachFixture, ctx context.Context, rawURL string) {
	t.Helper()
	prov := toolCallThenStop("WebFetch", fetchInputJSON(rawURL))
	switch kind {
	case "worker":
		payload := map[string]any{"summary": "dial probe"}
		intentID, err := f.ts.AddNode("intent", payload, 0, "running", "planner", nil)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(payload)
		w := NewWorker(prov, "test-model", f.workDir, nil, 0, 3)
		if _, _, err := w.Execute(ctx, "work#1", f.expID, nil, f.ts, &db.Node{ID: intentID, Payload: raw}, passHooks{}, nil, nil, nil); err != nil {
			t.Fatal(err)
		}
	case "planner":
		p := NewPlanner(prov, "test-model", f.workDir, nil, 0, 3)
		if _, _, err := p.Plan(ctx, f.expID, nil, f.ts, "probe goal", nil, passHooks{}, nil); err != nil {
			t.Fatal(err)
		}
	case "pentest":
		c := NewChatAgent(prov, "test-model", t.TempDir(), nil, 0)
		c.SetGuard(guard.New())
		if _, err := c.Chat(ctx, "pentest", "conv-dial-pentest", "fetch it", 3, 0, false, nil); err != nil {
			t.Fatal(err)
		}
	case "chat":
		c := NewChatAgent(prov, "test-model", t.TempDir(), nil, 0)
		c.SetGuard(guard.New())
		if _, err := c.Chat(ctx, "assistant", "conv-dial-probe", "fetch it", 3, 0, false, nil); err != nil {
			t.Fatal(err)
		}
	}
}

// Each agent kind that carries WebFetch reaches a pinned name at its pinned
// address, and once the name answers another address it connects nowhere and
// asks. Orchestration-only agents (auto, mainagent) carry no WebFetch at all.
func TestWebFetchDialerWiredOnEveryAgentKind(t *testing.T) {
	for _, kind := range []string{"worker", "planner", "pentest", "chat"} {
		t.Run(kind, func(t *testing.T) {
			f := newHookReachFixture(t)
			d := testDB(t)
			t.Cleanup(func() { _ = d.Close() })
			addr, port, hits := listener(t, "pinned-reached")
			scope, res, dialer := dialFixture(t, d, f.taskID)
			dialer.route(webFetchPublicIP+":"+port, addr)
			dialer.route(webFetchAlternateIP+":"+port, addr)
			res.set("a.example", webFetchPublicIP)
			u := "http://a.example:" + port + "/"
			pinTarget(t, d, scope, u)
			ctx := intercept.WithTargetScope(t.Context(), scope)

			runAgentKind(t, kind, f, ctx, u)
			if hits.Load() != 1 || !slices.Equal(dialer.calls(), []string{webFetchPublicIP + ":" + port}) {
				t.Fatalf("pinned: hits=%d dialled %v, want the pinned address", hits.Load(), dialer.calls())
			}
			res.set("a.example", webFetchAlternateIP)
			runAgentKind(t, kind, f, ctx, u)
			if hits.Load() != 1 || len(dialer.calls()) != 1 {
				t.Fatalf("address changed: hits=%d dialled %v, want nothing more", hits.Load(), dialer.calls())
			}
			if keys := openRedirectRequests(t, d, f.taskID); len(keys) != 1 || keys[0] != "a.example:"+port {
				t.Fatalf("open requests = %v, want one for a.example:%s", keys, port)
			}
		})
	}
}

// A fresh connection must use only a public address even if the same name
// served a successful fetch earlier and interactive approvals are disabled.
func TestWebFetchWithPromptsOffRejectsChangedDNSBeforeDial(t *testing.T) {
	pinNoiseOff(t)
	dialer := newTestDialer()
	const host = "changing.example.test"
	ctx := approvedFixtureScope(t, t.Context(), dialer, host)
	scope, _ := intercept.TargetScopeFromContext(ctx)
	resolver := newTableResolver()
	scope.Interceptor.SetResolver(resolver)
	addr, port, publicHits := listener(t, "public-answer")
	privateAddr, _, privateHits := listener(t, "private-canary")
	dialer.route(webFetchPublicIP+":"+port, addr)
	dialer.route("127.0.0.1:"+port, privateAddr)
	resolver.set(host, webFetchPublicIP)
	u := "http://" + host + ":" + port + "/?token=dns-refusal-secret"
	if body, failed := callWebFetch(t, ctx, "", u); failed || !strings.Contains(body, "public-answer") {
		t.Fatalf("public control failed: %v %q", failed, body)
	}
	resolver.set(host, webFetchPublicIP, "127.0.0.1")
	if body, failed := callWebFetch(t, ctx, "", u); !failed || !strings.Contains(body, intercept.TargetNonPublic) ||
		strings.Contains(body, "dns-refusal-secret") {
		t.Fatalf("mixed DNS answer: want refusal without URL secret, got %v %q", failed, body)
	}
	if calls := dialer.calls(); !slices.Equal(calls, []string{webFetchPublicIP + ":" + port}) ||
		publicHits.Load() != 1 || privateHits.Load() != 0 {
		t.Fatalf("unexpected dial after DNS change: calls=%v public=%d private=%d", calls, publicHits.Load(), privateHits.Load())
	}
}

// Configuring an endpoint as an application's service does not make it an
// eligible WebFetch proxy, or permit a direct retry that skips the proxy.
func TestWebFetchRefusesUnregisteredDerivedProxy(t *testing.T) {
	pinNoiseOff(t)
	var accepts atomic.Int32
	proxy := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	proxy.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			accepts.Add(1)
		}
	}
	proxy.Start()
	t.Cleanup(proxy.Close)
	dialer := newTestDialer()
	pair := routedRedirectPair(t, dialer, webFetchAlternateIP)
	ctx := webFetchScopeWithoutApprovals(t.Context(), dialer)
	scope, _ := intercept.TargetScopeFromContext(ctx)
	scope.Interceptor.SetDerivedExemptions(func() []string { return []string{proxy.URL} })
	out, isErr := callWebFetch(t, ctx, proxy.URL, pair.start)
	if !isErr || !strings.Contains(out, "unverified proxy destination") {
		t.Fatalf("want refusal of unregistered proxy: error=%v out=%q", isErr, out)
	}
	if accepts.Load() != 0 || len(dialer.calls()) != 0 || pair.startHits.Load() != 0 || pair.finalHits.Load() != 0 {
		t.Fatalf("denied proxy accepted %d connections; direct dials=%v, target hits=%d/%d",
			accepts.Load(), dialer.calls(), pair.startHits.Load(), pair.finalHits.Load())
	}
}
