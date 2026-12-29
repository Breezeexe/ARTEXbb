package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
)

// Sandbox scope permits a simulated public target, not a local service even
// when a literal CIDR explicitly includes it.
func TestSandboxWebFetchBlocksNonScopeIP(t *testing.T) {
	requireSandboxForTest(t)
	pinNoiseOff(t)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("LOCAL_CANARY_BODY"))
	}))
	t.Cleanup(srv.Close)
	dialer := newTestDialer()
	public := routedHTTPURL(t, srv, webFetchPublicIP, dialer)
	ctx := approvedFixtureScope(t, t.Context(), dialer, webFetchPublicIP)

	unscoped := WithSandboxRunInfo(ctx, SandboxRunInfo{TaskID: "wf-block"})
	scoped := WithSandboxRunInfo(ctx, SandboxRunInfo{
		TaskID:     "wf-allow",
		ScopeCIDRs: []string{webFetchPublicIP + "/32", "127.0.0.1/32"},
	})
	for _, target := range []string{
		"http://169.254.169.254/latest/meta-data/",
		public + "/outside-scope",
		srv.URL + "/secret",
	} {
		body, failed := callWebFetch(t, unscoped, "", target)
		if !failed || !strings.Contains(body, "sandbox WebFetch blocked") {
			t.Fatalf("WebFetch(%s) should have been blocked, got isError=%v text=%q", target, failed, body)
		}
	}
	body, failed := callWebFetch(t, scoped, "", srv.URL+"/secret")
	if !failed || !strings.Contains(body, "non-public") {
		t.Fatalf("scope CIDR must not open loopback: error=%v text=%q", failed, body)
	}
	if len(dialer.calls()) != 0 || hits.Load() != 0 {
		t.Fatalf("denied requests opened %v and reached the canary %d times", dialer.calls(), hits.Load())
	}

	body, failed = callWebFetch(t, scoped, "", public+"/ok")
	if failed || !strings.Contains(body, "LOCAL_CANARY_BODY") || hits.Load() != 1 {
		t.Fatalf("scoped public control: error=%v text=%q hits=%d", failed, body, hits.Load())
	}
}

func TestExternalBashRequiresIsolation(t *testing.T) {
	previous := CurrentSandboxExecutor()
	SetSandboxExecutor(nil)
	t.Cleanup(func() { SetSandboxExecutor(previous) })
	called := false
	host := actool.Build(actool.Spec{Name: "Bash", Run: func(context.Context, json.RawMessage, *actool.ToolContext) (actool.Result, error) {
		called = true
		return actool.Text("ran"), nil
	}})
	result, err := (&sandboxBashTool{CoreTool: host}).Call(t.Context(), json.RawMessage(`{"command":"true"}`), nil)
	if err != nil || called || !result.IsError || !strings.Contains(result.Flatten(), ExternalProcessDenied) {
		t.Fatalf("host invoked=%v: %v %v", called, result, err)
	}
}
