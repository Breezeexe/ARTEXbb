package server

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/intercept"
	actool "github.com/Autumn-27/norma/tool"
)

func requireIsolatedPanelDB(t *testing.T) {
	t.Helper()
	ifaces, err := net.Interfaces()
	if err != nil || len(ifaces) != 1 || ifaces[0].Flags&net.FlagLoopback == 0 {
		t.Skip("requires an isolated loopback-only network")
	}
	// Do not use the installation's fallback configuration or a host Unix socket.
	dsn, err := url.Parse(os.Getenv("ARTEX_PG_DSN"))
	if err != nil || dsn.Hostname() == "" {
		t.Skip("requires an explicit TCP PostgreSQL test DSN inside the isolated network")
	}
	addr, err := netip.ParseAddr(dsn.Hostname())
	if err != nil || !addr.IsLoopback() || dsn.Query().Has("host") || dsn.Query().Has("service") {
		t.Skip("requires a loopback literal as the PostgreSQL test host")
	}
}

func TestExternalDenialPreservesLocalPolicyDocuments(t *testing.T) {
	requireIsolatedPanelDB(t)
	f := newPolicyHTTPFixture(t)
	panel := httptest.NewServer(f.h)
	defer panel.Close()

	var accepts atomic.Int32
	service := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	service.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			accepts.Add(1)
		}
	}
	service.Start()
	defer service.Close()

	// Verify the listener is reachable to the test and counts TCP connections,
	// not just requests reaching its HTTP handler.
	resp, err := service.Client().Get(service.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	service.Client().CloseIdleConnections()
	if resp.StatusCode != http.StatusNoContent || accepts.Load() != 1 {
		t.Fatalf("local listener control: status=%d connections=%d, want 204 and one connection", resp.StatusCode, accepts.Load())
	}

	callPanel := func(method, path, body string, status int, out any) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, panel.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+f.token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := panel.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != status {
			t.Fatalf("%s %s: got status %d, want %d", method, path, resp.StatusCode, status)
		}
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("%s %s: decode response: %v", method, path, err)
		}
	}
	const secret = "private-query-fixture"
	destination := service.URL + "/rules?token=" + secret
	document := "Правила программы\nРазрешённая цель: [внутренняя ссылка](" + destination + ")\n"
	review := parseTestPolicy(t, f, f.company, document)
	review.Items[0].Rejected = true
	review.Items[1].Kind, review.Items[1].Text = "scope", service.URL+"/rules"
	draft, err := json.Marshal(map[string]any{
		"source_type": "manual", "source_url": destination, "source_document": document,
		"normalized_policy": map[string]any{"rules_review": review},
	})
	if err != nil {
		t.Fatal(err)
	}
	var created policyMetadata
	callPanel(http.MethodPost, policyPath(f.company, ""), string(draft), http.StatusCreated, &created)
	if created.Status != "draft" || created.PolicyVersionID <= 0 {
		t.Fatal("document was not saved as a draft with an ID")
	}
	path := policyPath(f.company, policySuffix(created.PolicyVersionID))
	var approved policyMetadata
	callPanel(http.MethodPost, path+"/approve", policyApproveBody, http.StatusOK, &approved)
	assertDocument := func() {
		t.Helper()
		var got policyDetail
		callPanel(http.MethodGet, path, "", http.StatusOK, &got)
		if got.Status != "approved" || got.CompanyID != f.company || got.PolicyVersionID != created.PolicyVersionID ||
			got.SourceURL != destination || got.SourceDocument != document {
			t.Fatal("stored document, provenance, or approval changed")
		}
	}
	assertDocument()
	if got := accepts.Load(); got != 1 {
		t.Fatalf("storing, approving or reading the document touched its link: connections=%d, want 1", got)
	}

	ic := intercept.New(f.pg)
	ic.SetServiceEndpoints(func() ([]string, error) { return []string{service.URL}, nil })
	ctx := intercept.WithTargetScope(t.Context(), intercept.TargetScope{
		Interceptor: ic, Enabled: func() bool { return false },
	})
	input, err := json.Marshal(map[string]string{"url": destination})
	if err != nil {
		t.Fatal(err)
	}
	result, err := agent.NewWebFetchTool(ctx, "", "").Call(ctx, input, &actool.ToolContext{})
	if err != nil {
		t.Fatal(err)
	}
	out := result.Flatten()
	if !result.IsError || !strings.Contains(out, intercept.TargetNonPublic) || strings.Contains(out, secret) {
		// Avoid printing the secret even if the contract regresses.
		t.Fatal("expected a redacted non-public destination refusal")
	}
	assertDocument()
	if got := accepts.Load(); got != 1 {
		t.Fatalf("refused external operation reached the service: connections=%d, want 1", got)
	}
}
