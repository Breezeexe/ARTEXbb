package server

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

const workspaceOrigin = "http://127.0.0.1:8787"

func workspaceRequest(method, path, token, body string) *http.Request {
	r := httptest.NewRequest(method, workspaceOrigin+path, strings.NewReader(body))
	r.RemoteAddr = "172.29.0.1:12345"
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if method == "POST" {
		r.Header.Set("Origin", workspaceOrigin)
		r.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}

func workspaceHTTP(t *testing.T, h http.Handler, r *http.Request, want int) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s: got %d, want %d", r.Method, r.URL.Path, w.Code, want)
	}
	return w
}

func openWorkspace(t *testing.T, h http.Handler) string {
	t.Helper()
	w := workspaceHTTP(t, h, workspaceRequest("POST", "/api/auth/workspace", "", "{}"), 200)
	token := readPolicyResponse[struct{ Token string }](t, w).Token
	if token == "" || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Set-Cookie") != "" {
		t.Fatal("expected a non-cacheable bearer session, not a cookie")
	}
	return token
}

func TestLocalWorkspaceOpensWithoutPassword(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	f.exec(t, "UPDATE users SET password_hash=NULL")
	f.exec(t, "DELETE FROM user_sessions")
	s := &Server{m: f.s.m}
	WithLocalWorkspace(netip.MustParseAddr("172.29.0.1"))(s)
	h := s.Handler()
	token := openWorkspace(t, h)
	w := workspaceHTTP(t, h, workspaceRequest("GET", "/api/me", token, ""), 200)
	me := readPolicyResponse[meResponse](t, w)
	if me.ID != f.actor || me.AuthMethod != "local_workspace" {
		t.Fatal("expected the sole operator, not a password session")
	}
	workspaceHTTP(t, h, workspaceRequest("GET", "/api/companies", token, ""), 200)
	workspaceHTTP(t, h, workspaceRequest("GET", "/api/companies", "", ""), 401)
}

func TestLocalWorkspaceUpgradeAndRestart(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	v := createTestHTTPPolicy(t, f)
	f.s.m.dir = t.TempDir()
	if w := f.request("POST", "/api/workspace/write", f.token, `{"path":"local.md","content":"Пример"}`, nil); w.Code != 200 {
		t.Fatalf("pre-upgrade document: %d", w.Code)
	}
	start := func() http.Handler {
		s := &Server{m: f.s.m}
		WithLocalWorkspace(netip.MustParseAddr("172.29.0.1"))(s)
		return s.Handler()
	}
	h := start()
	workspaceHTTP(t, h, workspaceRequest("GET", "/api/me", f.token, ""), 401)
	for _, name := range []string{"login", "init", "change-password", "logout"} {
		workspaceHTTP(t, h, workspaceRequest("POST", "/api/auth/"+name, f.token, "{}"), 404)
	}
	token := openWorkspace(t, h)
	path := policyPath(f.company, policySuffix(v.PolicyVersionID))
	other := policyPath(f.other, policySuffix(v.PolicyVersionID))
	workspaceHTTP(t, h, workspaceRequest("GET", other, token, ""), 404)
	workspaceHTTP(t, h, workspaceRequest("POST", path+"/approve", token, policyApproveBody), 200)

	h = start()
	workspaceHTTP(t, h, workspaceRequest("GET", path, token, ""), 401)
	token = openWorkspace(t, h)
	doc := workspaceHTTP(t, h, workspaceRequest("GET", "/api/workspace/read?path=local.md", token, ""), 200)
	if got := readPolicyResponse[struct{ Content string }](t, doc); got.Content != "Пример" {
		t.Fatal("local document lost on upgrade")
	}
	w := workspaceHTTP(t, h, workspaceRequest("GET", path, token, ""), 200)
	got := readPolicyResponse[policyDetail](t, w)
	if got.CompanyID != f.company || got.ContentSHA256 != v.ContentSHA256 ||
		!strings.Contains(got.SourceDocument, policyDocumentMarker) ||
		len(got.Decisions) != 1 || got.Decisions[0].ActorID != f.actor {
		t.Fatal("restart changed program, policy, document or audit identity")
	}
	r := workspaceRequest("POST", path+"/revoke", token, "")
	r.Body = bodyWithAction(policyRevokeBody, func() {
		f.exec(t, "UPDATE public.user_sessions SET revoked_at=now()")
	})
	workspaceHTTP(t, h, r, 401)
	token = openWorkspace(t, h)
	w = workspaceHTTP(t, h, workspaceRequest("GET", path, token, ""), 200)
	if got := readPolicyResponse[policyDetail](t, w); got.Status != "approved" || len(got.Decisions) != 1 {
		t.Fatal("revocation during request body read did not block the operation")
	}
}

func TestLocalWorkspaceDirectTransport(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	s := &Server{m: f.s.m}
	WithLocalWorkspace(netip.MustParseAddr("172.29.0.1"))(s)
	h := s.Handler()
	request := func() *http.Request {
		return workspaceRequest("POST", "/api/auth/workspace", "", "{}")
	}
	token := tokenOf(t, workspaceHTTP(t, h, request(), 200))
	for name, modify := range map[string]func(*http.Request){
		"external":           func(r *http.Request) { r.RemoteAddr = "203.0.113.1:12345" },
		"container":          func(r *http.Request) { r.RemoteAddr = "172.29.0.2:12345" },
		"container loopback": func(r *http.Request) { r.RemoteAddr = "127.0.0.1:12345" },
		"other host":         func(r *http.Request) { r.Host = "other.invalid:8787"; r.Header.Set("Origin", "http://"+r.Host) },
		"other port":         func(r *http.Request) { r.Host = "localhost:8080"; r.Header.Set("Origin", "http://"+r.Host) },
		"other origin":       func(r *http.Request) { r.Header.Set("Origin", "http://localhost:8787") },
		"duplicate origin":   func(r *http.Request) { r.Header.Add("Origin", "https://other.invalid") },
		"same site":          func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") },
		"forwarded":          func(r *http.Request) { r.Header.Set("Forwarded", "for=127.0.0.1") },
		"forwarded for":      func(r *http.Request) { r.Header.Set("X-Forwarded-For", "127.0.0.1") },
	} {
		t.Run(name, func(t *testing.T) {
			r := request()
			modify(r)
			workspaceHTTP(t, h, r, 403)
			r = workspaceRequest("GET", "/api/me", token, "")
			r.Header.Set("Origin", workspaceOrigin)
			modify(r)
			workspaceHTTP(t, h, r, 403)
		})
	}
	for _, name := range []string{"Origin", "Sec-Fetch-Site", "Content-Type"} {
		r := request()
		r.Header.Del(name)
		workspaceHTTP(t, h, r, 403)
	}
	workspaceHTTP(t, f.h, request(), 404) // password deployment never issues these sessions
}

func TestLocalWorkspaceRequiresSoleActiveOperator(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	s := &Server{m: f.s.m}
	WithLocalWorkspace(netip.MustParseAddr("172.29.0.1"))(s)
	h := s.Handler()
	token := openWorkspace(t, h)
	f.exec(t, "INSERT INTO public.users (username) VALUES ('another')")
	workspaceHTTP(t, h, workspaceRequest("POST", "/api/auth/workspace", "", "{}"), 403)
	workspaceHTTP(t, h, workspaceRequest("GET", "/api/me", token, ""), 401)
	f.exec(t, "UPDATE public.users SET disabled_at=now()")
	workspaceHTTP(t, h, workspaceRequest("POST", "/api/auth/workspace", "", "{}"), 403)
	f.exec(t, "UPDATE public.users SET disabled_at=NULL WHERE username='another'")
	w := workspaceHTTP(t, h, workspaceRequest("GET", "/api/me", openWorkspace(t, h), ""), 200)
	if got := readPolicyResponse[meResponse](t, w); got.ID == f.actor || got.Username != "another" {
		t.Fatal("account name or break-glass designation overrode the active operator")
	}
	f.exec(t, "ALTER TABLE public.users RENAME TO inaccessible_users")
	workspaceHTTP(t, h, workspaceRequest("POST", "/api/auth/workspace", "", "{}"), 503)
}
