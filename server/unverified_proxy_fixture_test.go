package server

import (
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/sandbox"
)

// Approval of a proxy's socket cannot attest where that proxy forwards a
// request. Exercise real approval/pins, then require the independent transport
// boundary to refuse it, even with sandbox scope and DNS/config changes.
func assertUnverifiedProxyRefused(t *testing.T, sandboxed bool, scheme, rebound string, change func(*gateServer, *Task)) {
	t.Helper()
	g := newGateServer(t)
	on := true
	task := g.newTask(t, db.TaskCreateOptions{TargetGate: &on})
	target, hits, host, port := routedCountingServer(t, g)
	proxy, proxyHits, _, proxyPort := routedCountingServer(t, g)
	key := net.JoinHostPort("proxy.example.com", proxyPort)
	res := &countingResolver{answers: map[string][]string{"proxy.example.com": {"93.184.216.42"}}}
	g.m.interceptor.SetResolver(res)
	dialer := newRouteDialer(g)
	dialer.route(net.JoinHostPort("93.184.216.42", proxyPort), proxy.Listener.Addr().String())
	ctx := gatedCtx(task, 0)
	if sandboxed {
		sandboxRequired(t)
		ctx = agent.WithSandboxRunInfo(ctx, agent.SandboxRunInfo{TaskID: task.ID, ScopeDomains: []string{"proxy.example.com"}, ScopeCIDRs: []string{"93.184.216.0/24"}})
		ctx = sandbox.WithResolver(ctx, res.LookupIPs)
	}
	wantRefusal := "TARGET_NON_PUBLIC: unverified proxy destination"
	direct := g.s.buildCustomTool(&db.Tool{Key: "proxy-control", Kind: "http", Exec: execJSON(t, map[string]any{"url": target.URL})})
	approveTarget(t, g, task, direct, func() (string, bool) { return callTool(t, direct, ctx, `{}`, nil) }, net.JoinHostPort(host, port))
	if out, bad := callTool(t, direct, ctx, `{}`, nil); bad || !strings.Contains(out, "probe-reached") || hits.Load() != 1 {
		t.Fatalf("direct positive control: bad=%v out=%q hits=%d", bad, out, hits.Load())
	}
	tool := g.s.buildCustomTool(&db.Tool{Key: "proxy-control", Kind: "http", Exec: execJSON(t, map[string]any{"url": target.URL, "proxy": scheme + "://user:fixture-secret@" + key})})
	expectedProxyHits := int64(0)
	beforeDials, beforeRows := len(dialer.calls()), targetRowCount(t, g.m.pg, task.ID)
	refused := func() {
		t.Helper()
		out, bad := callTool(t, tool, ctx, `{}`, nil)
		if !bad || !strings.Contains(out, wantRefusal) || strings.Contains(out, "fixture-secret") {
			t.Fatalf("unverified proxy: bad=%v out=%q", bad, out)
		}
		if proxyHits.Load() != expectedProxyHits || hits.Load() != 1 || len(dialer.calls()) != beforeDials || targetRowCount(t, g.m.pg, task.ID) != beforeRows {
			t.Fatalf("refusal caused traffic or an approval request: proxy=%d target=%d dials=%v", proxyHits.Load(), hits.Load(), dialer.calls())
		}
	}
	refused()
	// An independent direct-hop approval is valid, but cannot turn the tool's
	// unchecked forwarding proxy into a trusted recorder transport.
	approvalCtx := intercept.WithDirectHop(gatedCtx(task, 0))
	if r := intercept.GateRenderedURL(approvalCtx, "WebFetch", "http://"+key); r.Code != intercept.TargetApprovalPending {
		t.Fatalf("proxy socket approval setup: %+v", r)
	}
	id, _, _, ok := openTargetRequest(t, g.m.pg, task.ID, key)
	if !ok {
		t.Fatal("missing direct-hop approval")
	}
	decide(t, g, id, "allowed")
	pn, _ := net.LookupPort("tcp", proxyPort)
	pins, err := g.m.pg.ActiveTargetPins(taskRef(t, task), "proxy.example.com", pn)
	if err != nil || len(pins) != 1 || len(pins[0].PinnedIPs) != 1 || pins[0].PinnedIPs[0] != "93.184.216.42" {
		t.Fatalf("direct-hop pin setup: %+v %v", pins, err)
	}
	// Verify the independent direct-hop pin really opens the expected socket;
	// it is the forwarding use, not the socket or the whole HTTP tool, denied.
	directProxy := &http.Transport{Proxy: nil, DialContext: intercept.PinnedDialerDirect("WebFetch"), DisableKeepAlives: true}
	defer directProxy.CloseIdleConnections()
	request, _ := http.NewRequestWithContext(approvalCtx, http.MethodGet, "http://"+key+"/pin-control", nil)
	reply, err := directProxy.RoundTrip(request)
	if err != nil {
		t.Fatalf("direct-hop pin positive control: %v", err)
	}
	_, _ = io.Copy(io.Discard, reply.Body)
	reply.Body.Close()
	if reply.StatusCode != 200 || proxyHits.Load() != 1 {
		t.Fatalf("direct-hop response=%d hits=%d", reply.StatusCode, proxyHits.Load())
	}
	expectedProxyHits = 1
	beforeDials = len(dialer.calls())
	beforeRows = targetRowCount(t, g.m.pg, task.ID)
	refused()
	if rebound != "" {
		res.set("proxy.example.com", rebound)
		if sandboxed && rebound == "169.254.169.254" {
			wantRefusal = "sandbox http tool blocked: tool proxy"
		}
	}
	if rebound != "" && rebound != "93.184.216.42" {
		request, _ := http.NewRequestWithContext(approvalCtx, http.MethodGet, "http://"+key+"/rebound-control", nil)
		reply, err := directProxy.RoundTrip(request)
		if reply != nil {
			reply.Body.Close()
		}
		want := intercept.TargetApprovalPending
		if rebound == "169.254.169.254" {
			want = intercept.TargetNonPublic
		}
		if err == nil || !strings.Contains(err.Error(), want) || proxyHits.Load() != expectedProxyHits || len(dialer.calls()) != beforeDials {
			t.Fatalf("direct-hop rebound control: %v hits=%d dials=%v", err, proxyHits.Load(), dialer.calls())
		}
		beforeRows = targetRowCount(t, g.m.pg, task.ID)
	}
	if change != nil {
		change(g, task)
	}
	refused()
	// The transport snapshot hook must not be reached by an unverified proxy.
	calls := 0
	httpToolTransportHook = func() { calls++ }
	t.Cleanup(func() { httpToolTransportHook = nil })
	refused()
	httpToolTransportHook = nil
	if calls != 0 {
		t.Fatal("unverified proxy reached the transport construction hook")
	}
}

// Exercise the transport snapshot during a real direct call separately from
// the early refusal of an unchecked forwarding proxy.
func assertDirectTransportSnapshot(t *testing.T, change func(*gateServer, *Task)) {
	t.Helper()
	g := newGateServerWithProxy(t, recordingProxyTestAddr(t))
	g.m.mu.Lock()
	g.m.globalProxy = ""
	g.m.trafficOn = false
	g.m.mu.Unlock()
	on := true
	task := g.newTask(t, db.TaskCreateOptions{TargetGate: &on})
	srv, hits, host, port := routedCountingServer(t, g)
	tool := g.s.buildCustomTool(&db.Tool{Key: "snapshot-control", Kind: "http", Exec: execJSON(t, map[string]any{"url": srv.URL, "use_recording_proxy": true})})
	ctx := gatedCtx(task, 0)
	if agent.SandboxRequired() {
		ctx = agent.WithSandboxRunInfo(ctx, agent.SandboxRunInfo{TaskID: task.ID, ScopeCIDRs: []string{"93.184.216.34/32"}})
	}
	call := func() (string, bool) { return callTool(t, tool, ctx, `{}`, nil) }
	approveTarget(t, g, task, tool, call, net.JoinHostPort(host, port))
	changes := 0
	httpToolTransportHook = func() { changes++; change(g, task) }
	t.Cleanup(func() { httpToolTransportHook = nil })
	out, bad := call()
	httpToolTransportHook = nil
	if bad || !strings.Contains(out, "probe-reached") || hits.Load() != 1 || changes != 1 {
		t.Fatalf("mid-call snapshot: bad=%v out=%q hits=%d changes=%d", bad, out, hits.Load(), changes)
	}
	want := net.JoinHostPort(host, port)
	dials := newRouteDialer(g).calls()
	if len(dials) != 1 || dials[0] != want {
		t.Fatalf("snapshot dialed %v, want only %s", dials, want)
	}
}

// A real hostname is resolved again after transport construction. Changing
// the interactive gate cannot admit a private rebound, and restoring the gate
// cannot silently transfer the original approval to another public address.
func TestSandboxHTTPToolRechecksHostnameAfterGateChange(t *testing.T) {
	for _, tc := range []struct {
		name, rebound, want string
		gateOn              bool
	}{
		{"gate off still denies metadata", "169.254.169.254", "egress denied: destination is local, internal, or otherwise non-public", false},
		{"gate restored still denies metadata", "169.254.169.254", "egress denied: destination is local, internal, or otherwise non-public", true},
		{"gate restored requires new public pin", "93.184.216.43", intercept.TargetApprovalPending, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sandboxRequired(t)
			g := newGateServer(t)
			on := true
			task := g.newTask(t, db.TaskCreateOptions{TargetGate: &on})
			srv, hits, _, port := routedCountingServer(t, g)
			host := "rebind.example.com"
			key := net.JoinHostPort(host, port)
			res := &countingResolver{answers: map[string][]string{host: {"93.184.216.34"}}}
			g.m.interceptor.SetResolver(res)
			newRouteDialer(g).route(net.JoinHostPort("93.184.216.43", port), srv.Listener.Addr().String())
			ctx := agent.WithSandboxRunInfo(gatedCtx(task, 0), agent.SandboxRunInfo{TaskID: task.ID, ScopeDomains: []string{host}, ScopeCIDRs: []string{"93.184.216.0/24"}})
			ctx = sandbox.WithResolver(ctx, res.LookupIPs)
			tool := g.s.buildCustomTool(&db.Tool{Key: "hostname-rebind", Kind: "http", Exec: execJSON(t, map[string]any{"url": "http://" + key})})
			call := func() (string, bool) { return callTool(t, tool, ctx, `{}`, nil) }
			approveTarget(t, g, task, tool, call, key)
			changes := 0
			httpToolTransportHook = func() {
				changes++
				if code, body := g.do(t, "PATCH", "/api/tasks/"+task.ID, `{"target_gate":false}`); code != 200 {
					t.Fatalf("gate off: %d %v", code, body)
				}
				res.set(host, tc.rebound)
				if tc.gateOn {
					if code, body := g.do(t, "PATCH", "/api/tasks/"+task.ID, `{"target_gate":true}`); code != 200 {
						t.Fatalf("gate on: %d %v", code, body)
					}
				}
			}
			t.Cleanup(func() { httpToolTransportHook = nil })
			out, bad := call()
			httpToolTransportHook = nil
			if !bad || !strings.Contains(out, tc.want) || changes != 1 || hits.Load() != 0 || len(newRouteDialer(g).calls()) != 0 {
				t.Fatalf("rebind at dial: bad=%v out=%q changes=%d hits=%d dials=%v", bad, out, changes, hits.Load(), newRouteDialer(g).calls())
			}
		})
	}
}
