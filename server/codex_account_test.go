package server

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

func TestCodexAccountLocalOnly(t *testing.T) {
	s := &Server{}
	WithLocalWorkspace(netip.MustParseAddr("172.29.0.1"))(s)
	h := s.Handler()
	for _, op := range []string{"account", "login", "cancel", "test", "logout"} {
		method := "POST"
		if op == "account" {
			method = "GET"
		}
		path := "/api/codex/" + op
		if _, pattern := s.apiRoutes().Handler(workspaceRequest(method, path, "", "")); pattern != method+" "+path {
			t.Errorf("missing %s", path)
		}
		if _, pattern := (&Server{}).apiRoutes().Handler(workspaceRequest(method, path, "", "")); pattern != "" {
			t.Fatal("exposed to password deployments")
		}
		workspaceHTTP(t, h, workspaceRequest(method, path, "", ""), 401)
	}
}

func TestCodexWorkspaceSessionIndependence(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	f.s.m.dir = t.TempDir()
	s := &Server{m: f.s.m, ctx: t.Context()}
	WithLocalWorkspace(netip.MustParseAddr("172.29.0.1"))(s)
	h := s.Handler()
	token := openWorkspace(t, h)
	const path = "/api/codex/"
	w := workspaceHTTP(t, h, workspaceRequest("GET", path+"account", token, ""), 200)
	if w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), `"state":"signed_out"`) {
		t.Fatal("expected uncached, disconnected status")
	}
	for _, body := range []string{`{"apiKey":"no"}`, `{"password":"no"}`, `{"type":"apiKey"}`, `null`, `{}{}`} {
		workspaceHTTP(t, h, workspaceRequest("POST", path+"login", token, body), 400)
	}
	for _, body := range []string{`{}`, `{"revision":"r","mode":"standard","mode":"daybreak"}`, `{"mode":"standard","revision":"r","prompt":"no"}`} {
		workspaceHTTP(t, h, workspaceRequest("POST", path+"test", token, body), 400)
	}
	for _, header := range []string{"Sec-Fetch-Site", "Origin", "Content-Type"} {
		r := workspaceRequest("POST", path+"login", token, "{}")
		r.Header.Del(header)
		workspaceHTTP(t, h, r, 403)
	}
	workspaceHTTP(t, h, workspaceRequest("POST", path+"test", token, `{"revision":"old","mode":"daybreak"}`), 409)
	t.Setenv("PATH", t.TempDir()) // no Codex installed, no live handshake
	w = workspaceHTTP(t, h, workspaceRequest("POST", path+"login", token, "{}"), 200)
	if !strings.Contains(w.Body.String(), `"state":"unavailable"`) || strings.Contains(w.Body.String(), "exec:") {
		t.Fatal("missing binary must not leak process errors")
	}
	workspaceHTTP(t, h, workspaceRequest("GET", "/api/me", token, ""), 200)
	workspaceHTTP(t, h, workspaceRequest("POST", "/api/workspace/write", token, `{"path":"local.md","content":"Notes"}`), 200)
	w = workspaceHTTP(t, h, workspaceRequest("GET", "/api/workspace/read?path=local.md", token, ""), 200)
	if !strings.Contains(w.Body.String(), "Notes") {
		t.Fatal("Codex outage blocked local documents")
	}
	r := workspaceRequest("POST", path+"login", token, "")
	r.Body = bodyWithAction("{}", func() {
		f.exec(t, "UPDATE public.user_sessions SET revoked_at=now()")
	})
	workspaceHTTP(t, h, r, 401)
	token = openWorkspace(t, h)
	if _, err := f.pg.CreateUser(db.NewUser{Username: "another-operator"}); err != nil {
		t.Fatal(err)
	}
	// Workspace middleware rejects a previously valid session as soon as the
	// operator is no longer unique, before reaching the Codex route.
	workspaceHTTP(t, h, workspaceRequest("GET", path+"account", token, ""), 401)
}
