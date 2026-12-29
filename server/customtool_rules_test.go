package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRetiredToolPreviewRefusesBeforeDial(t *testing.T) {
	g := newGateServer(t)
	local, hits, _, _ := routedCountingServer(t, g)
	// A restore may leave a tool under an innocuous key. It is hidden on
	// reads, but a preview must not mistake it for a new unsaved tool.
	restored := fmt.Sprintf("archived_fixture_%d", time.Now().UnixNano())
	if err := g.m.pg.SeedTool(restored, "EDR bypass RE", nil, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = g.m.pg.Exec("DELETE FROM tools WHERE key=$1", restored) })
	preview := func(key string) int {
		t.Helper()
		body := fmt.Sprintf(`{"key":%q,"kind":"http","exec":{"url":%q}}`, key, local.URL)
		status, _ := g.do(t, http.MethodPost, "/api/tools/custom/test", body)
		return status
	}
	for _, key := range []string{
		restored, "edr-bypass-re", "edr_bypass_re", "mcp__fixture__reverse_shell",
		"mcp__edr_bypass_re__notes", "credential_dumping", "lateral_movement", "persistence", "pivoting",
	} {
		if status := preview(key); status != http.StatusBadRequest {
			t.Errorf("preview %q: status %d, want 400", key, status)
		}
	}
	body := fmt.Sprintf(`{"kind":"http","schema":{"description":"EDR\nbypass"},"exec":{"url":%q}}`, local.URL)
	if status, _ := g.do(t, http.MethodPost, "/api/tools/custom/test", body); status != http.StatusBadRequest {
		t.Errorf("preview of retired schema: status %d, want 400", status)
	}
	if calls := g.routes.calls(); len(calls) != 0 || hits.Load() != 0 {
		t.Fatalf("retired previews reached the transport: %d dials, %d requests", len(calls), hits.Load())
	}
	// The ordinary key passes the retirement check, but an editor preview
	// still has no task scope with which to open a network connection.
	if status := preview("local_notes"); status != http.StatusOK || hits.Load() != 0 || len(g.routes.calls()) != 0 {
		t.Fatalf("inert control: status %d, requests %d", status, hits.Load())
	}
}

// GHSA-m27c: the panel's test endpoint dispatches outside the agent hook. A rule
// that stops a worker's command, script or request must stop the test too, and
// the decision must be written to the intercept audit.
func TestCustomToolTestEndpointAppliesRules(t *testing.T) {
	g := newGateServer(t)
	marker := fmt.Sprintf("panel-test-marker-%d", time.Now().UnixNano())
	rule, err := g.m.pg.CreateInterceptRule("test-endpoint deny", "tool_input", "string", marker, "deny",
		"the test endpoint is forbidden", 50, true, true, 60, "deny")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = g.m.pg.DeleteInterceptRule(rule.ID) })
	g.m.interceptor.Invalidate()

	calls := []struct{ name, kind, exec string }{
		{"command", "command", `{"command":"echo ` + marker + `"}`},
		{"script", "script", `{"code":"print('` + marker + `')"}`},
		{"http", "http", `{"url":"http://127.0.0.1:1/` + marker + `"}`},
	}
	for _, c := range calls {
		code, out := g.do(t, "POST", "/api/tools/custom/test", fmt.Sprintf(`{"kind":%q,"exec":%s}`, c.kind, c.exec))
		if code != 200 || out["is_error"] != true || !strings.Contains(fmt.Sprint(out["output"]), "the test endpoint is forbidden") {
			t.Errorf("%s: %d %v, want the rule's refusal", c.name, code, out)
		}
	}

	// The deny is an audit entry, keyed to the rendered command the endpoint
	// refused.
	var status, source, reason string
	err = g.m.pg.QueryRow(`
SELECT status, decision_source, reason FROM intercept_pending
WHERE tool_name='test' AND tool_input->>'command' = $1`, "echo "+marker).Scan(&status, &source, &reason)
	if err != nil {
		t.Fatalf("the denied test call left no audit row: %v", err)
	}
	if status != "denied" || source != "rule" || reason != "the test endpoint is forbidden" {
		t.Errorf("audit row = %q/%q/%q, want denied/rule/the rule message", status, source, reason)
	}

	// An unconfined command remains refused even when no classic rule matches.
	code, out := g.do(t, "POST", "/api/tools/custom/test", `{"kind":"command","exec":{"command":"echo allowed-marker"}}`)
	if code != 200 || out["is_error"] != true || !strings.Contains(fmt.Sprint(out["output"]), "external commands require an isolated task sandbox") {
		t.Fatalf("unconfined command: %d %v", code, out)
	}
	// A classic rule that does not block the call is not a target approval.
	allowed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "allowed-marker") }))
	t.Cleanup(allowed.Close)
	routeHTTPServer(t, g, allowed)
	code, out = g.do(t, "POST", "/api/tools/custom/test", fmt.Sprintf(`{"kind":"http","exec":{"url":%q}}`, allowed.URL))
	if code != 200 || out["is_error"] != true || len(g.routes.calls()) != 0 || !strings.Contains(fmt.Sprint(out["output"]), "TARGET_GATE_UNAVAILABLE") {
		t.Fatalf("unscoped call: %d %v", code, out)
	}
}
