package server

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/sandbox"
)

// dnsTable answers lookups from a table, without the network; a name it does
// not know fails as a lookup error would.
func dnsTable(answers map[string][]string) func(context.Context, string) ([]netip.Addr, error) {
	return func(_ context.Context, host string) ([]netip.Addr, error) {
		ips, ok := answers[host]
		if !ok {
			return nil, errors.New("lookup " + host + ": no such host")
		}
		out := make([]netip.Addr, 0, len(ips))
		for _, ip := range ips {
			out = append(out, netip.MustParseAddr(ip))
		}
		return out, nil
	}
}

// A registered recording proxy does not run when the scoped hostname
// cannot be resolved. The same setup reaches a separately validated target.
func TestSandboxHTTPToolProxyRefusesTargetDNSError(t *testing.T) {
	sandboxRequired(t)
	dst, hits := canaryServer(t, "127.0.0.1", nil)
	fixture := newHTTPPolicyFixture(t)
	target := fixture.addHost(dst, "ok.allowed.example")
	recorder := startBrowserTestRecorder(t)
	fixture.recorder(recorder)
	server := &Server{m: &Manager{traffic: recorder, trafficOn: true}}
	ctx := fixture.context(sandboxCtx([]string{"allowed.example"}, nil))

	bad := execJSON(t, httpExec{URL: "http://nxdomain.allowed.example/", UseRecordingProxy: true})
	res, err := server.runHTTPTool(ctx, "probe", bad, nil, nil)
	if err != nil || !res.IsError || !strings.Contains(res.Flatten(), "TARGET_RESOLVE_FAILED") || hits.Load() != 0 {
		t.Fatalf("unresolved target: error=%v result=%s origin hits=%d", err, res.Flatten(), hits.Load())
	}

	good := execJSON(t, httpExec{URL: target + "/", UseRecordingProxy: true})
	res, err = server.runHTTPTool(ctx, "probe", good, nil, nil)
	if err != nil || res.IsError || !strings.Contains(res.Flatten(), "CANARY_BODY") || hits.Load() != 1 {
		t.Fatalf("resolved target: error=%v result=%s origin hits=%d", err, res.Flatten(), hits.Load())
	}
}

// A target answering the metadata address next to a public one is refused
// before making a connection, even through the trusted recording proxy.
func TestSandboxHTTPToolProxyRefusesDualAMetadataTarget(t *testing.T) {
	sandboxRequired(t)
	dst, hits := canaryServer(t, "127.0.0.1", nil)
	fixture := newHTTPPolicyFixture(t)
	target := fixture.addHost(dst, "dual.allowed.example")
	fixture.answers["dual.allowed.example"] = append(fixture.answers["dual.allowed.example"], "169.254.169.254")
	recorder := startBrowserTestRecorder(t)
	fixture.recorder(recorder)
	server := &Server{m: &Manager{traffic: recorder, trafficOn: true}}
	ctx := fixture.context(sandboxCtx([]string{"allowed.example"}, nil))
	spec := execJSON(t, httpExec{URL: target + "/receipt", UseRecordingProxy: true})
	res, err := server.runHTTPTool(ctx, "probe", spec, nil, nil)
	if err != nil || !res.IsError || !strings.Contains(res.Flatten(), "egress denied") || hits.Load() != 0 {
		t.Fatalf("mixed DNS result: error=%v result=%s origin hits=%d", err, res.Flatten(), hits.Load())
	}
}

// Every transport the sandbox builds for an http tool call has keep-alive off
// and the sandbox dialer: direct with the gate off or on, an operator proxy,
// and the recording proxy setting falling back to the global proxy.
func TestSandboxHTTPTransportKeepAlivesOff(t *testing.T) {
	policy := agent.SandboxEgressPolicy(sandboxCtx([]string{"allowed.example"}, []string{"127.0.0.1/32"}))
	gateOn := intercept.WithTargetScope(context.Background(), intercept.TargetScope{TaskID: "7", Enabled: func() bool { return true }})
	s := &Server{m: &Manager{globalProxy: "http://127.0.0.1:3128"}}
	direct := "http://api.allowed.example/"
	for _, c := range []struct {
		name string
		ctx  context.Context
		spec httpExec
	}{
		{"direct, gate off", context.Background(), httpExec{URL: direct}},
		{"direct, gate on", gateOn, httpExec{URL: direct}},
		{"operator proxy", context.Background(), httpExec{URL: direct, Proxy: "http://127.0.0.1:8080"}},
		{"operator proxy, gate on", gateOn, httpExec{URL: direct, Proxy: "127.0.0.1:8080"}},
		{"recording proxy via the global proxy", context.Background(), httpExec{URL: direct, UseRecordingProxy: true}},
	} {
		base, _ := s.httpToolTransport(c.ctx, "probe", s.chooseHTTPToolProxy(c.spec))
		tr := sandboxHTTPTransport(base, func(context.Context) *sandbox.EgressPolicy { return policy }, nil)
		if tr == nil || tr.DialContext == nil {
			t.Fatalf("%s: transport %+v, want one with the sandbox dialer", c.name, tr)
		}
		if !tr.DisableKeepAlives {
			t.Fatalf("%s: DisableKeepAlives = false, want keep-alive off on every sandbox transport", c.name)
		}
	}
}
