package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"testing"
	"time"
)

// Opt in after building web/out with npm run build:static. This uses the real
// workspace session, policy API and a disposable two-program database.
func TestPolicyImportBrowser(t *testing.T) {
	if os.Getenv("ARTEX_TEST_POLICY_BROWSER") != "1" {
		t.Skip("set ARTEX_TEST_POLICY_BROWSER=1 with web/out, Playwright and Chromium available")
	}
	f := newPolicyHTTPFixture(t)
	first := createTestHTTPPolicy(t, f)
	f.expect(t, 200, "POST", policyPath(f.company, policySuffix(first.PolicyVersionID)+"/approve"), policyApproveBody)
	f.runWorkspaceBrowser(t, "scripts/import-rules-browser.mjs",
		"/api/companies/{companyID}/policy-versions", "/api/companies/{companyID}/policy-versions/")
}

// Only serve the workspace session, program directory and routes under test.
func (f *policyHTTPFixture) runWorkspaceBrowser(t *testing.T, script string, routes ...string) {
	t.Helper()
	s := &Server{m: f.s.m, llmOn: f.s.llmOn, llmDirect: f.s.llmDirect}
	WithLocalWorkspace(netip.MustParseAddr("127.0.0.1"))(s)
	api := s.Handler()
	mux := http.NewServeMux()
	mux.Handle("POST /api/auth/workspace", api)
	mux.Handle("GET /api/me", api)
	mux.Handle("GET /api/companies", api)
	for _, route := range routes {
		mux.Handle(route, api)
	}
	mux.HandleFunc("/api/", http.NotFound)
	mux.Handle("/", http.FileServer(http.Dir("../web/out")))

	// Translate only the fixture's ephemeral port, never a foreign origin.
	ts := httptest.NewUnstartedServer(nil)
	host := ts.Listener.Addr().String()
	ts.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host {
			http.NotFound(w, r)
			return
		}
		r.Host = "127.0.0.1:8787"
		if r.Header.Get("Origin") == "http://"+host {
			r.Header.Set("Origin", workspaceOrigin)
		}
		mux.ServeHTTP(w, r)
	})
	ts.Start()
	defer ts.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "--test", script)
	cmd.Dir = "../web"
	cmd.Env = append(os.Environ(), "ARTEX_TEST_URL="+ts.URL)
	out, err := cmd.CombinedOutput()
	t.Logf("%s", out)
	if err != nil {
		t.Fatal(err)
	}
}
