package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
)

// Step 2.1: the custom http tool connects directly through the pinned dialer
// in a gated scope, and a gated worker's WebFetch end to end.

// routeDialer is the base dialer of the gate in these tests: it records every
// address, connects the routed TEST-NET addresses to local listeners, and
// refuses the rest.
type routeDialer struct {
	mu     sync.Mutex
	routes map[string]string
	dialed []string
}

func newRouteDialer(g *gateServer) *routeDialer {
	if g.routes != nil {
		return g.routes
	}
	d := &routeDialer{routes: map[string]string{}}
	g.m.interceptor.SetBaseDialer(d.dial)
	g.routes = d
	return d
}

// A fixture identity is public-shaped, but its socket is opened only through
// the exact local route. This never changes the production perimeter policy.
func routeHTTPServer(t *testing.T, g *gateServer, srv *httptest.Server) string {
	t.Helper()
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	key := net.JoinHostPort("93.184.216.34", port)
	newRouteDialer(g).route(key, srv.Listener.Addr().String())
	srv.URL = "http://" + key
	return key
}

func routedCountingServer(t *testing.T, g *gateServer) (*httptest.Server, *atomic.Int64, string, string) {
	srv, hits, _, port := countingServer(t)
	routeHTTPServer(t, g, srv)
	return srv, hits, "93.184.216.34", port
}

func (d *routeDialer) route(addr, to string) {
	d.mu.Lock()
	d.routes[addr] = to
	d.mu.Unlock()
}

func (d *routeDialer) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	d.mu.Lock()
	d.dialed = append(d.dialed, addr)
	to, ok := d.routes[addr]
	d.mu.Unlock()
	if !ok {
		return nil, &net.OpError{Op: "dial", Net: network, Err: errors.New("no route in the test dialer")}
	}
	return (&net.Dialer{}).DialContext(ctx, network, to)
}

func (d *routeDialer) calls() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.dialed)
}

func (r *countingResolver) set(host string, ips ...string) {
	r.mu.Lock()
	r.answers[host] = ips
	r.mu.Unlock()
}

// approveTarget opens the request of a gated http tool call on key and approves it.
func approveTarget(t *testing.T, g *gateServer, task *Task, tool interface {
	Name() string
}, call func() (string, bool), key string) {
	t.Helper()
	if out, isErr := call(); !isErr || !strings.Contains(out, "TARGET_APPROVAL_PENDING") {
		t.Fatalf("%s before the approval: error=%v out=%q", tool.Name(), isErr, out)
	}
	id, _, _, ok := openTargetRequest(t, g.m.pg, task.ID, key)
	if !ok {
		t.Fatalf("no request on %s", key)
	}
	decide(t, g, id, "allowed")
}

// A gated direct call reaches its target at the pinned address; once the name
// answers another address, the rendered-URL gate passes on the cached answer
// and the dial connects nowhere.
func TestCustomHTTPDirectDialPinned(t *testing.T) {
	g := newGateServer(t)
	on := true
	task := g.newTask(t, db.TaskCreateOptions{TargetGate: &on})
	srv, hits, _, port := countingServer(t)
	res := &countingResolver{answers: map[string][]string{"api.example.com": {"93.184.216.34"}}}
	g.m.interceptor.SetResolver(res)
	dialer := newRouteDialer(g)
	dialer.route("93.184.216.34:"+port, srv.Listener.Addr().String())
	dialer.route("93.184.216.36:"+port, srv.Listener.Addr().String())
	key := "api.example.com:" + port
	tool := g.s.buildCustomTool(&db.Tool{Key: "probe_dial", Kind: "http",
		Exec: execJSON(t, map[string]any{"url": "http://" + key + "/dial"})})
	call := func() (string, bool) { return callTool(t, tool, gatedCtx(task, 0), `{}`, nil) }
	approveTarget(t, g, task, tool, call, key)

	if out, isErr := call(); isErr || !strings.Contains(out, "probe-reached") || hits.Load() != 1 {
		t.Fatalf("pinned call: error=%v out=%q hits=%d", isErr, out, hits.Load())
	}
	res.set("api.example.com", "93.184.216.36")
	out, isErr := call()
	if !isErr || !strings.Contains(out, "TARGET_APPROVAL_PENDING: the connection to "+key+" was not opened") || hits.Load() != 1 {
		t.Fatalf("rebound name: error=%v out=%q hits=%d", isErr, out, hits.Load())
	}
	if got := dialer.calls(); !slices.Equal(got, []string{"93.184.216.34:" + port}) {
		t.Fatalf("dialled %v, want the pinned address once", got)
	}
	if _, toolName, input, ok := openTargetRequest(t, g.m.pg, task.ID, key); !ok || toolName != "probe_dial" || !strings.Contains(input, "dial") {
		t.Fatalf("request at the dial: ok=%v tool=%q input=%s", ok, toolName, input)
	}
}

// The final direct dial and proxy selection are guarded independently of
// the interactive target gate and the presence of a task.
func TestCustomHTTPTransportGuardIndependentOfInteractiveGate(t *testing.T) {
	s := &Server{}
	direct := httpExec{URL: "http://api.example.test/"}
	proxied := httpExec{URL: direct.URL, Proxy: "http://127.0.0.1:1"}
	scope := func(on bool) context.Context {
		return intercept.WithTargetScope(t.Context(), intercept.TargetScope{TaskID: "7", Enabled: func() bool { return on }})
	}
	for name, ctx := range map[string]context.Context{"no scope": t.Context(), "flag off": scope(false), "flag on": scope(true)} {
		tr, recorder := s.httpToolTransport(ctx, "probe", s.chooseHTTPToolProxy(direct))
		if tr == nil || recorder || tr.Proxy != nil || tr.DialContext == nil || !tr.DisableKeepAlives {
			t.Fatalf("%s: want a guarded direct transport without proxy or keep-alive", name)
		}
		tr, recorder = s.httpToolTransport(ctx, "probe", s.chooseHTTPToolProxy(proxied))
		if tr == nil || recorder || tr.DialContext == nil {
			t.Fatalf("%s: malformed unverified proxy transport", name)
		}
		conn, err := tr.DialContext(ctx, "tcp", "127.0.0.1:1")
		if conn != nil {
			_ = conn.Close()
		}
		if err == nil || conn != nil || !strings.Contains(err.Error(), "unverified proxy destination") {
			t.Fatalf("%s: unverified proxy dial returned %v, %v", name, conn, err)
		}
	}
}

// as is, a bare host:port gets "http://"; never a doubled scheme.
func TestHTTPProxyTransportProxyScheme(t *testing.T) {
	req := httptest.NewRequest("GET", "http://api.example.com/", nil)
	for _, c := range []struct {
		name, globalProxy string
		spec              httpExec
		want              string
	}{
		{"recording proxy, global proxy with a scheme", "http://127.0.0.1:3128", httpExec{UseRecordingProxy: true}, "http://127.0.0.1:3128"},
		{"operator proxy with a scheme", "", httpExec{Proxy: "http://10.0.0.5:8080"}, "http://10.0.0.5:8080"},
		{"operator proxy as bare host:port", "", httpExec{Proxy: " 10.0.0.5:8080 "}, "http://10.0.0.5:8080"},
	} {
		s := &Server{m: &Manager{globalProxy: c.globalProxy}}
		tr, recorder := s.httpProxyTransport(s.chooseHTTPToolProxy(c.spec))
		if tr == nil || recorder || tr.Proxy == nil {
			t.Fatalf("%s: transport %+v, want a proxy transport", c.name, tr)
		}
		u, err := tr.Proxy(req)
		if err != nil || u == nil || u.String() != c.want {
			t.Fatalf("%s: Proxy(req) = %v, %v; want %s", c.name, u, err, c.want)
		}
	}
}

// passRoundTripper stands in for an http.DefaultTransport that is not an
// *http.Transport; it hands every request to the original transport.
type passRoundTripper struct{ next http.RoundTripper }

func (p passRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return p.next.RoundTrip(r)
}

// With http.DefaultTransport replaced by another RoundTripper, a gated direct
// call still gets a transport with the pinned dialer instead of a panic.
func TestHTTPToolTransportDefaultTransportNotStd(t *testing.T) {
	orig := http.DefaultTransport
	http.DefaultTransport = passRoundTripper{next: orig}
	defer func() { http.DefaultTransport = orig }()
	ctx := intercept.WithTargetScope(context.Background(), intercept.TargetScope{TaskID: "7", Enabled: func() bool { return true }})
	s := &Server{}
	tr, _ := s.httpToolTransport(ctx, "probe", s.chooseHTTPToolProxy(httpExec{URL: "http://api.example.com/"}))
	if tr == nil || tr.DialContext == nil {
		t.Fatalf("transport %+v, want one with the pinned dialer", tr)
	}
}

// A redirect of a pinned origin to a pinned hop: the hop is dialled at the
// hop's pinned address.
func TestCustomHTTPRedirectHopDialPinned(t *testing.T) {
	g := newGateServer(t)
	on := true
	task := g.newTask(t, db.TaskCreateOptions{TargetGate: &on})
	final, finalHits, _, finalPort := countingServer(t)
	hopKey := "hop.example.com:" + finalPort
	start, _, startAddr := redirectingServer(t, "http://"+hopKey+"/final")
	_, startPort, _ := net.SplitHostPort(startAddr)
	originKey := "api.example.com:" + startPort
	res := &countingResolver{answers: map[string][]string{"api.example.com": {"93.184.216.34"}, "hop.example.com": {"93.184.216.35"}}}
	g.m.interceptor.SetResolver(res)
	dialer := newRouteDialer(g)
	dialer.route("93.184.216.34:"+startPort, start.Listener.Addr().String())
	dialer.route("93.184.216.35:"+finalPort, final.Listener.Addr().String())
	// Were the hop dialled at the origin's address, it would still reach it.
	dialer.route("93.184.216.34:"+finalPort, final.Listener.Addr().String())
	tool := g.s.buildCustomTool(&db.Tool{Key: "probe_hop", Kind: "http",
		Exec: execJSON(t, map[string]any{"url": "http://" + originKey + "/start"})})
	call := func() (string, bool) { return callTool(t, tool, gatedCtx(task, 0), `{}`, nil) }
	approveTarget(t, g, task, tool, call, originKey)
	approveTarget(t, g, task, tool, call, hopKey)

	before := len(dialer.calls())
	if out, isErr := call(); isErr || !strings.Contains(out, "probe-reached") || finalHits.Load() != 1 {
		t.Fatalf("pinned hop: error=%v out=%q", isErr, out)
	}
	if got := dialer.calls()[before:]; !slices.Equal(got, []string{"93.184.216.34:" + startPort, "93.184.216.35:" + finalPort}) {
		t.Fatalf("dialled %v, want the origin's then the hop's pinned address", got)
	}
}

// An unscoped preview must neither dial nor request a task approval.
func TestCustomToolTestEndpointDialRequiresScope(t *testing.T) {
	g := newGateServer(t)
	on := true
	g.newTask(t, db.TaskCreateOptions{TargetGate: &on})
	dialer := newRouteDialer(g)
	origin, hits, _, port := countingServer(t)
	const host = "93.184.216.34"
	dialer.route(net.JoinHostPort(host, port), origin.Listener.Addr().String())
	before := 0
	if err := g.m.pg.QueryRow(`SELECT count(*) FROM intercept_pending WHERE decision_source='target' OR target_key IS NOT NULL`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	code, out := g.do(t, "POST", "/api/tools/custom/test", fmt.Sprintf(`{"kind":"http","exec":{"url":"http://%s:%s/test"}}`, host, port))
	if code != 200 || out["is_error"] != true || hits.Load() != 0 || len(dialer.calls()) != 0 {
		t.Fatalf("test endpoint: %d %v hits=%d dialled %v", code, out, hits.Load(), dialer.calls())
	}
	after := 0
	if err := g.m.pg.QueryRow(`SELECT count(*) FROM intercept_pending WHERE decision_source='target' OR target_key IS NOT NULL`).Scan(&after); err != nil || after != before {
		t.Fatalf("the test endpoint wrote %d target rows (%v)", after-before, err)
	}
}

// A custom http tool that goes through a proxy: the target pin is name-only,
// since the proxy makes the connection to the target, and the proxy here
// connects to a peer nobody pinned. The tool's own proxy is a gate target
// (formerly the known limit OPEN-6): the call waits for its approval, then the
// proxy is dialled through the pinned dialer. The recording and global proxies
// are not checked here and are dialled as before.
func TestCustomHTTPOwnProxyGated(t *testing.T) {
	assertUnverifiedProxyRefused(t, false, "http", "", nil)
}

func TestTargetGateEndToEndDialRebindBlocked(t *testing.T) {
	g := newGateServer(t)
	on := true
	task := g.newTask(t, db.TaskCreateOptions{TargetGate: &on})
	pg := g.m.pg
	srv, hits, _, port := countingServer(t)
	res := &countingResolver{answers: map[string][]string{"api.example.com": {"93.184.216.34"}}}
	g.m.interceptor.SetResolver(res)
	dialer := newRouteDialer(g)
	dialer.route("93.184.216.34:"+port, srv.Listener.Addr().String())
	dialer.route("93.184.216.36:"+port, srv.Listener.Addr().String())
	key := "api.example.com:" + port
	target := "http://" + key + "/e2e"
	p := &toolScript{calls: fetches(target, target, target), results: make(chan string, 16),
		hold: map[int64]chan struct{}{2: make(chan struct{}), 3: make(chan struct{})}}
	done := runScriptedWorker(t, g, task, p)

	var id int64
	waitUntil(t, "the first request", func() bool {
		var ok bool
		id, _, _, ok = openTargetRequest(t, pg, task.ID, key)
		return ok
	})
	decide(t, g, id, "allowed")
	if r := p.next(t); !strings.Contains(r, "probe-reached") || hits.Load() != 1 {
		t.Fatalf("first call after the approval: %q hits=%d", r, hits.Load())
	}

	res.set("api.example.com", "93.184.216.36")
	close(p.hold[2])
	if r := p.next(t); !strings.Contains(r, "TARGET_APPROVAL_PENDING: the connection to "+key+" was not opened") || hits.Load() != 1 {
		t.Fatalf("second call, rebound at the dial: %q hits=%d", r, hits.Load())
	}
	newIP, toolName, _, ok := openTargetRequest(t, pg, task.ID, key)
	if !ok || newIP == id || toolName != "WebFetch" {
		t.Fatalf("new_ip request: ok=%v id=%d tool=%q", ok, newIP, toolName)
	}
	detail, err := pg.GetInterceptDetail(newIP)
	if err != nil || detail == nil || detail.Audit == nil || detail.Audit.Targets[0].Reason != "new_ip" ||
		!slices.Equal(detail.Audit.Targets[0].ResolvedIPs, []string{"93.184.216.36"}) {
		t.Fatalf("new_ip request detail = %+v, %v", detail, err)
	}
	decide(t, g, newIP, "allowed")
	close(p.hold[3])
	if r := p.next(t); !strings.Contains(r, "probe-reached") || hits.Load() != 2 {
		t.Fatalf("third call after the new_ip approval: %q hits=%d", r, hits.Load())
	}
	if got := dialer.calls(); !slices.Equal(got, []string{"93.184.216.34:" + port, "93.184.216.36:" + port}) {
		t.Fatalf("dialled %v", got)
	}
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("the worker run did not end")
	}
}

func approveFixtureIP(t *testing.T, m *Manager, task *Task) {
	t.Helper()
	if _, err := m.pg.Assets().AddOperatorScope(mustTaskID(t, task.ID), "ip", "93.184.216.34", "local HTTP fixture"); err != nil {
		t.Fatal(err)
	}
}
