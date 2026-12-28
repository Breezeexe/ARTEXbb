package server

import (
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
)

// Gate on: the tool's own proxy is a target. An approved target URL does not
// let the call reach an unapproved proxy: the proxy is not dialled and a
// request opens on its host:port, recorded without the proxy credentials.
func TestCustomHTTPGatedOwnProxyNotDialed(t *testing.T) {
	assertUnverifiedProxyRefused(t, false, "http", "", nil)
}

func TestCustomHTTPOwnProxyHostnameRebindingRefused(t *testing.T) {
	assertUnverifiedProxyRefused(t, false, "http", "93.184.216.43", nil)
}

func TestCustomHTTPOwnProxyGateOffDenied(t *testing.T) {
	g := newGateServer(t)
	off := false
	task := g.newTask(t, db.TaskCreateOptions{TargetGate: &off})
	_, hits, host, port := countingServer(t)
	tool := g.s.buildCustomTool(&db.Tool{Key: "probe_gate_off", Kind: "http",
		Exec: execJSON(t, map[string]any{"url": "http://api.example.com/", "proxy": "http://" + host + ":" + port})})
	if out, isErr := callTool(t, tool, gatedCtx(task, 0), `{}`, nil); !isErr || !strings.Contains(out, "TARGET_NON_PUBLIC") || hits.Load() != 0 {
		t.Fatalf("gate off, loopback proxy: error=%v out=%q hits=%d", isErr, out, hits.Load())
	}
}

// ARTEX_SANDBOX=required with the gate on: a proxy outside the task's egress
// scope is refused by the sandbox before the target gate sees the call, so it
// opens no approval request, on the proxy or on the target.
func TestSandboxHTTPToolOutOfScopeOwnProxyOpensNoRequest(t *testing.T) {
	g := newGateServer(t)
	on := true
	task := g.newTask(t, db.TaskCreateOptions{TargetGate: &on})
	target, targetHits := canaryServer(t, "127.0.0.1", nil)
	routeHTTPServer(t, g, target)
	sandboxRequired(t)
	ctx := agent.WithSandboxRunInfo(gatedCtx(task, 0), agent.SandboxRunInfo{
		TaskID: task.ID, ScopeCIDRs: []string{"93.184.216.34/32"},
	})
	for _, proxy := range []string{"http://93.184.217.7:3128", "socks5://93.184.217.7:1080"} {
		tool := g.s.buildCustomTool(&db.Tool{Key: "probe_sb_proxy", Kind: "http", Exec: execJSON(t, map[string]any{
			"method": "GET", "url": target.URL + "/", "proxy": proxy,
		})})
		out, isErr := callTool(t, tool, ctx, `{}`, nil)
		if !isErr || !strings.Contains(out, "sandbox http tool blocked: tool proxy") {
			t.Fatalf("out-of-scope proxy %s: error=%v out=%q", proxy, isErr, out)
		}
	}
	if n := targetRowCount(t, g.m.pg, task.ID); n != 0 {
		t.Fatalf("out-of-scope proxy opened %d target request(s)", n)
	}
	if targetHits.Load() != 0 {
		t.Fatalf("target reached: hits=%d", targetHits.Load())
	}
}

// ARTEX_SANDBOX=required with the gate on: an in-scope socks5 proxy passes the
// sandbox scope check (which accepts web schemes only) and goes on to the gate.
func TestSandboxHTTPToolInScopeSOCKSOwnProxyGated(t *testing.T) {
	assertUnverifiedProxyRefused(t, true, "socks5", "", nil)
}

func TestSandboxHTTPToolGatesOwnProxy(t *testing.T) {
	assertUnverifiedProxyRefused(t, true, "http", "", nil)
}
