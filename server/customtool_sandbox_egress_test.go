package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/sandbox"
	actool "github.com/Autumn-27/norma/tool"
)

// sandboxRequired puts the process in ARTEX_SANDBOX=required mode for one test.
func sandboxRequired(t *testing.T) {
	t.Helper()
	prev := agent.CurrentSandboxExecutor()
	agent.SetSandboxExecutor(&agent.SandboxExecutor{Mode: sandbox.ModeRequired})
	t.Cleanup(func() { agent.SetSandboxExecutor(prev) })
}

// canaryServer counts every request it receives. ip is the loopback address it
// listens on (127.0.0.1 or 127.0.0.2, both on lo).
func canaryServer(t *testing.T, ip string, h http.HandlerFunc) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	hits := new(atomic.Int32)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if h != nil {
			h(w, r)
			return
		}
		_, _ = w.Write([]byte("CANARY_BODY"))
	}))
	ln, err := net.Listen("tcp", ip+":0")
	if err != nil {
		t.Fatalf("listen %s: %v", ip, err)
	}
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)
	return srv, hits
}

func sandboxCtx(domains, cidrs []string) context.Context {
	return agent.WithSandboxRunInfo(context.Background(), agent.SandboxRunInfo{
		TaskID: "custom-http-egress", ScopeDomains: domains, ScopeCIDRs: cidrs,
	})
}

func runHTTPSpec(t *testing.T, ctx context.Context, spec map[string]any) actool.Result {
	t.Helper()
	raw, _ := json.Marshal(spec)
	res, err := (&Server{}).runHTTPTool(ctx, "probe", raw, map[string]any{}, nil)
	if err != nil {
		t.Fatalf("runHTTPTool: %v", err)
	}
	return res
}

// A URL outside the task scope is refused before any request leaves.
func TestSandboxHTTPToolRefusesOutOfScopeURL(t *testing.T) {
	sandboxRequired(t)
	srv, hits := canaryServer(t, "127.0.0.1", nil)
	ctx := sandboxCtx([]string{"allowed.example"}, nil)

	res := runHTTPSpec(t, ctx, map[string]any{"method": "GET", "url": srv.URL + "/secret"})
	if !res.IsError || !strings.Contains(res.Flatten(), "egress denied") {
		t.Fatalf("out-of-scope URL not refused: isError=%v text=%q", res.IsError, res.Flatten())
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("out-of-scope server received %d request(s)", n)
	}
}

// A name in scope that resolves only to loopback is not dialed: the policy
// blocks internal DNS answers even when the name and CIDR are in scope.
func TestSandboxHTTPToolRefusesScopedNameResolvingToLoopback(t *testing.T) {
	sandboxRequired(t)
	srv, hits := canaryServer(t, "127.0.0.1", nil)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	ctx := sandbox.WithResolver(sandboxCtx([]string{"service.example.test"}, []string{"127.0.0.1/32"}),
		dnsTable(map[string][]string{"service.example.test": {"127.0.0.1"}}))

	res := runHTTPSpec(t, ctx, map[string]any{"method": "GET", "url": "http://service.example.test:" + port + "/"})
	if !res.IsError || !strings.Contains(res.Flatten(), "egress denied") {
		t.Fatalf("scoped name resolving to loopback not refused: isError=%v text=%q", res.IsError, res.Flatten())
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("loopback server received %d request(s)", n)
	}
}

// A redirect from an in-scope URL to a host outside the scope fails; the
// outside host never receives the request.
func TestSandboxHTTPToolRefusesRedirectOutOfScope(t *testing.T) {
	sandboxRequired(t)
	outside, outsideHits := canaryServer(t, "127.0.0.2", nil)
	fixture := newHTTPPolicyFixture(t)
	outsideOrigin := fixture.addHost(outside, "outside.example.test")
	inScope, inHits := canaryServer(t, "127.0.0.1", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, outsideOrigin+"/stolen", http.StatusFound)
	})
	origin := fixture.addHost(inScope, "allowed.example.test")
	ctx := fixture.context(sandboxCtx([]string{"allowed.example.test"}, nil))

	res := runHTTPSpec(t, ctx, map[string]any{"method": "GET", "url": origin + "/start"})
	if !res.IsError || !strings.Contains(res.Flatten(), "not in task scope") {
		t.Fatalf("out-of-scope redirect not refused: isError=%v text=%q", res.IsError, res.Flatten())
	}
	if n := inHits.Load(); n != 1 {
		t.Fatalf("in-scope server hits = %d, want 1", n)
	}
	if n := outsideHits.Load(); n != 0 {
		t.Fatalf("out-of-scope redirect target received %d request(s)", n)
	}
}

// A user-selected proxy cannot be trusted to enforce destination checks,
// even when the target itself is public and in scope.
func TestSandboxHTTPToolRefusesUncheckedProxy(t *testing.T) {
	sandboxRequired(t)
	target, targetHits := canaryServer(t, "127.0.0.1", nil)
	proxy, proxyHits := canaryServer(t, "127.0.0.2", nil)
	fixture := newHTTPPolicyFixture(t)
	origin := fixture.addHost(target, "allowed.example.test")
	proxyURL := fixture.addHost(proxy, "proxy.example.test")
	ctx := fixture.context(sandboxCtx([]string{"allowed.example.test", "proxy.example.test"}, nil))

	res := runHTTPSpec(t, ctx, map[string]any{"method": "GET", "url": origin + "/", "proxy": proxyURL})
	if !res.IsError || proxyHits.Load() != 0 || targetHits.Load() != 0 {
		t.Fatalf("unchecked proxy: isError=%v text=%q proxy hits=%d target hits=%d", res.IsError, res.Flatten(), proxyHits.Load(), targetHits.Load())
	}
	res = runHTTPSpec(t, ctx, map[string]any{"method": "GET", "url": origin + "/"})
	if res.IsError || !strings.Contains(res.Flatten(), "CANARY_BODY") || targetHits.Load() != 1 || proxyHits.Load() != 0 {
		t.Fatalf("direct control: isError=%v text=%q proxy hits=%d target hits=%d", res.IsError, res.Flatten(), proxyHits.Load(), targetHits.Load())
	}
}

func TestSandboxHTTPToolAllowsInScopeURL(t *testing.T) {
	sandboxRequired(t)
	srv, hits := canaryServer(t, "127.0.0.1", nil)
	fixture := newHTTPPolicyFixture(t)
	origin := fixture.addHost(srv, "allowed.example.test")
	ctx := fixture.context(sandboxCtx([]string{"allowed.example.test"}, nil))

	res := runHTTPSpec(t, ctx, map[string]any{"method": "GET", "url": origin + "/ok"})
	if res.IsError || !strings.Contains(res.Flatten(), "CANARY_BODY") {
		t.Fatalf("in-scope URL refused: isError=%v text=%q", res.IsError, res.Flatten())
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("in-scope server hits = %d, want 1", n)
	}
}

// Turning off the sandbox does not lift the hard deny on redirects. A
// permitted external request still connects to its validated destination.
func TestHTTPToolSandboxOffStillRefusesInternalRedirect(t *testing.T) {
	noSandbox(t)
	other, otherHits := canaryServer(t, "127.0.0.2", nil)
	srv, hits := canaryServer(t, "127.0.0.1", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/next", http.StatusFound)
	})
	fixture := newHTTPPolicyFixture(t)
	origin := fixture.add(srv)
	ctx := fixture.context(t.Context())

	res := runHTTPSpec(t, ctx, map[string]any{"method": "GET", "url": origin + "/"})
	if !res.IsError || !strings.Contains(res.Flatten(), "TARGET_NON_PUBLIC") {
		t.Fatalf("sandbox-off redirect not refused: isError=%v text=%q", res.IsError, res.Flatten())
	}
	if hits.Load() != 1 || otherHits.Load() != 0 {
		t.Fatalf("hits = %d/%d, want 1/0", hits.Load(), otherHits.Load())
	}
}

// customHTTPToolRow creates a Kind:"http" custom tool bound to the worker only,
// removed when the test ends.
func customHTTPToolRow(t *testing.T, pg *db.DB, key, rawURL string) *db.Tool {
	t.Helper()
	execRaw, _ := json.Marshal(map[string]any{"method": "GET", "url": rawURL})
	row := &db.Tool{
		Key: key, Description: "custom http egress probe", Kind: "http", Enabled: true,
		Agents: []string{"worker"}, Exec: execRaw,
		Schema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`),
	}
	_ = pg.DeleteCustomTool(key)
	if err := pg.CreateCustomTool(row); err != nil {
		t.Fatalf("create custom tool: %v", err)
	}
	t.Cleanup(func() {
		_ = pg.DeleteCustomTool(key)
		_, _ = pg.Exec(`DELETE FROM tool_usage WHERE tool_key=$1`, key)
	})
	return row
}

func openToolsPG(t *testing.T) *db.DB {
	t.Helper()
	dsn, _, err := db.DSN()
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	pg, err := db.Open(dsn)
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { pg.Close() })
	if err := pg.InitSecrets(t.TempDir()); err != nil {
		t.Fatalf("init secrets: %v", err)
	}
	return pg
}

// The planner never receives a Kind:"http" custom tool bound to the worker,
// sandbox on or off; the worker does.
func TestCustomHTTPToolNotResolvedForPlanner(t *testing.T) {
	pg := openToolsPG(t)
	t.Setenv("AGENT_CORE_DISABLE_INTERACTIVE_SHELL", "1")
	wireTools(pg, nil)
	t.Cleanup(func() { agent.SetToolResolve(nil) })
	s := &Server{m: &Manager{pg: pg}}
	row := customHTTPToolRow(t, pg, "sec_http_egress_planner_probe", "http://127.0.0.1:1/")
	base := []actool.CoreTool{s.buildCustomTool(row)}

	for _, required := range []bool{false, true} {
		if required {
			sandboxRequired(t)
		}
		ctx := context.Background()
		if required {
			ctx = sandboxCtx(nil, nil)
		}
		if _, ok := names(agent.ToolResolve()(ctx, "planner", base))[row.Key]; ok {
			t.Fatalf("sandbox required=%v: planner received the Kind:http tool", required)
		}
		if _, ok := names(agent.ToolResolve()(ctx, "worker", base))[row.Key]; !ok {
			t.Fatalf("sandbox required=%v: worker lost the Kind:http tool", required)
		}
	}
}

// End to end, as the worker gets it: the tool the worker resolves refuses a URL
// outside the task scope under the sandbox, and the target is never reached.
func TestCustomHTTPToolWorkerSandboxRefusesOutOfScope(t *testing.T) {
	pg := openToolsPG(t)
	t.Setenv("AGENT_CORE_DISABLE_INTERACTIVE_SHELL", "1")
	wireTools(pg, nil)
	t.Cleanup(func() { agent.SetToolResolve(nil) })
	sandboxRequired(t)
	srv, hits := canaryServer(t, "127.0.0.1", nil)
	s := &Server{m: &Manager{pg: pg}}
	row := customHTTPToolRow(t, pg, "sec_http_egress_worker_probe", srv.URL+"/secret?q={q}")

	ctx := sandboxCtx([]string{"allowed.example"}, nil)
	tool, ok := names(agent.ToolResolve()(ctx, "worker", []actool.CoreTool{s.buildCustomTool(row)}))[row.Key]
	if !ok {
		t.Fatal("worker did not receive the Kind:http tool")
	}
	res, err := tool.Call(ctx, json.RawMessage(`{"q":"x"}`), &actool.ToolContext{})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if !res.IsError || !strings.Contains(res.Flatten(), "egress denied") {
		t.Fatalf("worker Kind:http call outside the scope not refused: isError=%v text=%q", res.IsError, res.Flatten())
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("out-of-scope server received %d request(s)", n)
	}
}

func TestHTTPToolMalformedRedirectRedactsLocation(t *testing.T) {
	const marker = "location-secret-marker"
	origin, hits := canaryServer(t, "127.0.0.1", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "http://bad.example.test/%zz?token="+marker)
		w.WriteHeader(http.StatusFound)
	})
	fixture := newHTTPPolicyFixture(t)
	start := fixture.add(origin)
	res := runHTTPSpec(t, fixture.context(t.Context()), map[string]any{"url": start + "/start"})
	if !res.IsError || hits.Load() != 1 || strings.Contains(res.Flatten(), marker) {
		t.Errorf("redacted redirect failure required, origin hits=%d error=%v marker visible=%v", hits.Load(), res.IsError, strings.Contains(res.Flatten(), marker))
	}
}
