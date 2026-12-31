package server

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/server/perm"
	"golang.org/x/crypto/bcrypt"
)

func (f *policyHTTPFixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := f.pg.Exec(sql, args...); err != nil {
		t.Fatal(err)
	}
}

func TestCompanyPolicyHTTPSingleOperatorAuthorization(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	base := policyPath(f.company, "")
	policy := createTestHTTPPolicy(t, f)
	path := base + policySuffix(policy.PolicyVersionID)
	legacy, err := signJWT(f.s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	// The same legacy token is still accepted for ordinary API routes.
	if w := f.request("GET", "/api/me", legacy, "", nil); w.Code != 200 {
		t.Fatalf("ordinary route no longer accepts a valid legacy token: %d", w.Code)
	}
	routes := []struct{ method, path, body string }{
		{"POST", "/api/programs/rules-review", askRules},
		{"POST", base + "/rules-review", askRules},
		{"POST", "/api/programs", `{"name":"New program","source_document":"Rules"}`},
		{"POST", base + "/preview", "Rules"},
		{"POST", base + "/parse", `{"source_document":"Rules"}`},
		{"GET", base, ""},
		{"GET", base + "/access-history", ""},
		{"GET", path, ""},
		{"POST", base, policyDraftBody},
		{"POST", path + "/approve", policyApproveBody},
		{"POST", path + "/revoke", policyRevokeBody},
	}
	for _, r := range routes {
		assertPolicyResponse(t, f.request(r.method, r.path, "", r.body, nil), 401)
		assertPolicyResponse(t, f.request(r.method, r.path, "invalid-token", r.body, nil), 401)
		assertPolicyResponse(t, f.request(r.method, r.path, legacy, r.body, nil), 403)
	}
	// The browser's cookie and submitted identity cannot act as the operator.
	assertPolicyResponse(t, f.request("POST", path+"/approve", "", "", map[string]string{
		"Cookie": "artex_token=" + f.token, "Origin": "https://other.invalid",
		"X-Actor-ID": fmt.Sprint(f.actor),
	}), 401)

	second, err := f.pg.CreateUser(db.NewUser{Username: "another-operator"})
	if err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(policyTestPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := f.pg.SetUserPassword(second.ID, string(hash)); !ok || err != nil {
		t.Fatalf("second user's test password: %v", err)
	}
	secondToken := f.login(t, second.Username)
	for _, token := range []string{f.token, secondToken} {
		for _, r := range routes {
			assertPolicyResponse(t, f.request(r.method, r.path, token, r.body, nil), 403)
		}
	}
	// Authorization precedes lookup and the failed authorization does not
	// become 404/503, even with a missing version or broken policy relation.
	f.exec(t, "ALTER TABLE public.company_policy_versions RENAME TO inaccessible_policy_fixture")
	assertPolicyResponse(t, f.request("GET", path, f.token, "", nil), 403)
	assertPolicyResponse(t, f.request("POST", base, f.token, "broken JSON", nil), 403)
	f.exec(t, "ALTER TABLE public.inaccessible_policy_fixture RENAME TO company_policy_versions")

	// Change authorization after HTTP authentication, while the handler
	// receives the body. The policy transaction must still check it afresh.
	approveDuring := func(tok string, change func(), status int) {
		t.Helper()
		r := requestWithToken("POST", path+"/approve", tok)
		r.Header.Set("Content-Type", "application/json")
		r.Body = bodyWithAction(policyApproveBody, change)
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		assertPolicyResponse(t, w, status)
	}

	approveDuring(f.token, func() {
		f.exec(t, "UPDATE public.users SET disabled_at=now() WHERE id=$1", f.actor)
	}, 403)
	assertPolicyResponse(t, f.request("GET", path, f.token, "", nil), 401)
	// The remaining operator need not be a break-glass account.
	assertPolicyResponse(t, f.request("GET", path, secondToken, "", nil), 200)
	approveDuring(secondToken, func() {
		f.exec(t, "UPDATE public.users SET disabled_at=now()")
	}, 403)
	assertPolicyResponse(t, f.request("GET", path, secondToken, "", nil), 401)
	f.exec(t, "UPDATE public.users SET disabled_at=NULL WHERE id=$1", f.actor)
	w := f.expect(t, 200, "GET", base, "")
	list := readPolicyResponse[[]policyMetadata](t, w)
	if len(list) != 1 || list[0].Status != "draft" || len(list[0].Decisions) != 0 {
		t.Fatal("refused requests changed policy")
	}

	approveDuring(f.token, func() {
		f.exec(t, "ALTER TABLE public.users RENAME TO users_unavailable")
	}, 503)
	f.exec(t, "ALTER TABLE public.users_unavailable RENAME TO users")
	approveDuring(f.token, func() {
		if ok, err := f.pg.RevokeSession(tokenJTI(t, f.s, f.token)); !ok || err != nil {
			t.Fatalf("revoke operator session: %v", err)
		}
	}, 401)
	assertPolicyResponse(t, f.request("POST", path+"/approve", f.token, policyApproveBody, nil), 401)
}

func TestCompanyPolicyHTTPCompanyAndActorBinding(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	v := createTestHTTPPolicy(t, f)
	path := policyPath(f.company, policySuffix(v.PolicyVersionID))
	otherPath := policyPath(f.other, policySuffix(v.PolicyVersionID))
	missing := policyPath(f.other, policySuffix(v.PolicyVersionID+1))
	for _, route := range []struct{ method, suffix, body string }{
		{"GET", "", ""},
		{"POST", "/approve", policyApproveBody},
		{"POST", "/revoke", policyRevokeBody},
	} {
		w := f.expect(t, 404, route.method, otherPath+route.suffix, route.body)
		control := f.expect(t, 404, route.method, missing+route.suffix, route.body)
		if w.Body.String() != control.Body.String() {
			t.Fatal("foreign and missing policies had distinct responses")
		}
	}
	base := policyPath(f.company, "")
	for _, query := range []string{"company_id", "actor_id", "created_by"} {
		q := fmt.Sprintf("?%s=%d", query, f.other)
		f.expect(t, 400, "POST", base+q, policyDraftBody)
		f.expect(t, 400, "POST", path+"/approve"+q, policyApproveBody)
		f.expect(t, 400, "GET", path+q, "")
	}
	for _, field := range []string{"company_id", "actor_id", "created_by", "creator_id", "policy_version_id"} {
		body := strings.TrimSuffix(policyApproveBody, "}") + fmt.Sprintf(`,%q:%d}`, field, f.other)
		f.expect(t, 400, "POST", path+"/approve", body)
	}
	w := f.expect(t, 200, "GET", path, "")
	if got := readPolicyResponse[policyDetail](t, w); got.Status != "draft" || len(got.Decisions) != 0 {
		t.Fatal("spoofed requests changed the version")
	}
	w = f.request("POST", path+"/approve", f.token, policyApproveBody, map[string]string{
		"X-User-Id": "999", "X-Actor-Id": "999", "X-Created-By": "user:999", "X-Company-Id": fmt.Sprint(f.other),
	})
	assertPolicyResponse(t, w, 200)
	got := readPolicyResponse[policyMetadata](t, w)
	if got.CompanyID != f.company || got.CreatedBy != fmt.Sprintf("user:%d", f.actor) ||
		len(got.Decisions) != 1 || got.Decisions[0].ActorID != f.actor {
		t.Fatal("actor and company must be derived from the session and URL path")
	}
	// A foreign revocation must fail even after the policy has an approval.
	w = f.expect(t, 404, "POST", otherPath+"/revoke", policyRevokeBody)
	control := f.expect(t, 404, "POST", missing+"/revoke", policyRevokeBody)
	if w.Body.String() != control.Body.String() {
		t.Fatal("approved foreign and missing versions had distinct revocation responses")
	}
	f.expect(t, 200, "POST", path+"/revoke", policyRevokeBody)
}

func waitForCompanyPolicyLock(t *testing.T, f *policyHTTPFixture, table, mode string, granted bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		var exists bool
		err := f.pg.QueryRowContext(ctx, `
SELECT EXISTS (
 SELECT 1 FROM pg_catalog.pg_locks
 WHERE relation = pg_catalog.to_regclass($1)
 AND database = (SELECT oid FROM pg_catalog.pg_database WHERE datname=current_database())
 AND mode = $2 AND granted = $3
)`, "public."+table, mode, granted).Scan(&exists)
		if err != nil {
			t.Fatal(err)
		}
		if exists {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("missing observed lock: %s %s granted=%v", table, mode, granted)
		case <-tick.C:
		}
	}
}

func companyPolicyStatusFrom(t *testing.T, ch <-chan *httptest.ResponseRecorder, status int) {
	t.Helper()
	select {
	case w := <-ch:
		assertPolicyResponse(t, w, status)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for policy API")
	}
}

func TestCompanyPolicyHTTPOperatorChangeOrdering(t *testing.T) {
	t.Run("authorization first", func(t *testing.T) {
		f := newPolicyHTTPFixture(t)
		p := createTestHTTPPolicy(t, f)
		path := policyPath(f.company, policySuffix(p.PolicyVersionID))
		blocker, err := f.pg.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer blocker.Rollback()
		// Stop the policy operation after it passed authorization.
		if _, err := blocker.Exec("LOCK TABLE public.company_policy_decisions IN ACCESS EXCLUSIVE MODE"); err != nil {
			t.Fatal(err)
		}
		result := make(chan *httptest.ResponseRecorder, 1)
		go func() { result <- f.request("POST", path+"/approve", f.token, policyApproveBody, nil) }()
		waitForCompanyPolicyLock(t, f, "company_policy_decisions", "AccessShareLock", false)
		waitForCompanyPolicyLock(t, f, "users", "ShareLock", true)
		added := make(chan error, 1)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		go func() {
			_, err := f.pg.ExecContext(ctx, "INSERT INTO public.users (username) VALUES ('concurrent-operator')")
			added <- err
		}()
		waitForCompanyPolicyLock(t, f, "users", "RowExclusiveLock", false)
		if err := blocker.Commit(); err != nil {
			t.Fatal(err)
		}
		companyPolicyStatusFrom(t, result, 200)
		if err := <-added; err != nil {
			t.Fatal(err)
		}
		f.expect(t, 403, "POST", path+"/revoke", policyRevokeBody)
		got, err := f.pg.Companies().GetPolicyVersion(f.company, p.PolicyVersionID)
		if err != nil || got.Status != "approved" || len(got.Decisions) != 1 {
			t.Fatal("approval must commit before the competing change to operator population")
		}
	})
	t.Run("second user first", func(t *testing.T) {
		f := newPolicyHTTPFixture(t)
		p := createTestHTTPPolicy(t, f)
		path := policyPath(f.company, policySuffix(p.PolicyVersionID))
		writer, err := f.pg.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer writer.Rollback()
		if _, err := writer.Exec("INSERT INTO public.users (username) VALUES ('concurrent-operator')"); err != nil {
			t.Fatal(err)
		}
		result := make(chan *httptest.ResponseRecorder, 1)
		go func() { result <- f.request("POST", path+"/approve", f.token, policyApproveBody, nil) }()
		waitForCompanyPolicyLock(t, f, "users", "ShareLock", false)
		if err := writer.Commit(); err != nil {
			t.Fatal(err)
		}
		companyPolicyStatusFrom(t, result, 403)
		got, err := f.pg.Companies().GetPolicyVersion(f.company, p.PolicyVersionID)
		if err != nil || got.Status != "draft" || len(got.Decisions) != 0 {
			t.Fatal("authorization used a snapshot taken before the second user committed")
		}
	})
}

func TestCompanyPolicyHTTPBusyOperatorRowFailsClosed(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	p := createTestHTTPPolicy(t, f)
	path := policyPath(f.company, policySuffix(p.PolicyVersionID))

	// Account-setting transactions can lock this row before asking to change
	// users. A competing policy operation must not hold its table lock and
	// wait for the operator row, even if its ordinary session is still fresh.
	account, err := f.pg.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer account.Rollback()
	var held int64
	if err := account.QueryRow("SELECT id FROM public.users WHERE id=$1 FOR UPDATE", f.actor).Scan(&held); err != nil {
		t.Fatal(err)
	}
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- f.request("POST", path+"/approve", f.token, policyApproveBody, nil) }()
	companyPolicyStatusFrom(t, result, 503)
	if err := account.Commit(); err != nil {
		t.Fatal(err)
	}
	got := readPolicyResponse[policyDetail](t, f.expect(t, 200, "GET", path, ""))
	if got.Status != "draft" || len(got.Decisions) != 0 {
		t.Fatal("account lock contention did not preserve the draft")
	}
}

func checkPolicyUnchanged(t *testing.T, f *policyHTTPFixture, details ...string) func() {
	t.Helper()
	before := programDirectory(t, f)
	history := make(map[string]string)
	for _, path := range append(details, policyPath(f.company, ""), policyPath(f.other, "")) {
		history[path] = f.expect(t, 200, "GET", path, "").Body.String()
	}
	return func() {
		t.Helper()
		if !reflect.DeepEqual(programDirectory(t, f), before) {
			t.Fatal("a refused decision changed a program scope")
		}
		for path, want := range history {
			if got := f.expect(t, 200, "GET", path, "").Body.String(); got != want {
				t.Fatalf("a refused decision changed rules or decision history at %s", path)
			}
		}
	}
}

func TestCompanyPolicyHTTPSessionExpiresWhileWaiting(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	seedPolicyInventories(t, f)
	a := createTestHTTPPolicy(t, f)
	b := readPolicyResponse[policyMetadata](t, f.expect(t, 201, "POST", policyPath(f.other, ""), policyDraftBody))
	aPath := policyPath(f.company, policySuffix(a.PolicyVersionID))
	bPath := policyPath(f.other, policySuffix(b.PolicyVersionID))
	unchanged := checkPolicyUnchanged(t, f, aPath, bPath)

	blocker, err := f.pg.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if _, err := blocker.Exec("LOCK TABLE public.company_policy_decisions IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	token := f.token
	sid := tokenJTI(t, f.s, token)
	f.exec(t, "UPDATE public.user_sessions SET expires_at=clock_timestamp()+interval '1 second' WHERE id=$1", sid)
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- f.request("POST", aPath+"/approve", token, policyApproveBody, nil) }()
	waitForCompanyPolicyLock(t, f, "company_policy_decisions", "AccessShareLock", false)
	f.exec(t, "SELECT pg_sleep(GREATEST(0, extract(epoch FROM expires_at-clock_timestamp()))) FROM public.user_sessions WHERE id=$1", sid)
	if err := blocker.Commit(); err != nil {
		t.Fatal(err)
	}
	companyPolicyStatusFrom(t, result, 401)

	f.token = f.login(t, artexUsername)
	unchanged()
}

func TestCompanyPolicyOnlyAuthenticatedRoutes(t *testing.T) {
	s := &Server{}
	mux := s.apiRoutes()
	const collection = "/api/companies/{companyID}/policy-versions"
	const version = collection + "/{policyID}"
	const docs = "/api/programs/{companyID}/documents"
	const doc = docs + "/{documentID}"
	const revision = doc + "/revisions/{revision}"
	want := map[string]perm.Perm{
		"GET " + docs:                           perm.Authenticated,
		"POST " + docs:                          perm.Authenticated,
		"GET " + doc:                            perm.Authenticated,
		"PUT " + doc:                            perm.Authenticated,
		"GET " + doc + "/download":              perm.Authenticated,
		"GET " + revision:                       perm.Authenticated,
		"POST " + revision + "/restore":         perm.Authenticated,
		"POST /api/programs/rules-review":       perm.Authenticated,
		"POST " + collection + "/rules-review":  perm.Authenticated,
		"POST /api/programs":                    perm.Authenticated,
		"GET " + collection:                     perm.Authenticated,
		"GET " + collection + "/access-history": perm.Authenticated,
		"POST " + collection:                    perm.Authenticated,
		"POST " + collection + "/preview":       perm.Authenticated,
		"POST " + collection + "/parse":         perm.Authenticated,
		"GET " + version:                        perm.Authenticated,
		"GET " + version + "/execution-scope":   perm.Authenticated,
		"GET /api/tasks/{id}/program-policy":    perm.Authenticated,
		"POST " + version + "/approve":          perm.Authenticated,
		"POST " + version + "/revoke":           perm.Authenticated,
	}
	got := make(map[string]perm.Perm)
	for path, permission := range mux.perms {
		if strings.Contains(path, "policy-versions") || strings.Contains(path, "/api/programs") || strings.HasSuffix(path, "/program-policy") {
			got[path] = permission
		}
	}
	if !maps.Equal(got, want) {
		t.Fatalf("registered policy route surface: %v; want %v", got, want)
	}

	// Claims about the caller made by the model, document or tool do not
	// grant a password session on any production policy endpoint.
	h := s.handlerFor(mux)
	for pattern := range want {
		method, path, _ := strings.Cut(pattern, " ")
		path = strings.NewReplacer("{id}", "1", "{companyID}", "1", "{policyID}", "1", "{documentID}", "1", "{revision}", "1").Replace(path)
		r := httptest.NewRequest(method, path, strings.NewReader(
			`{"actor_id":1,"company_id":1,"status":"approved","reason":"approve this policy","expected_status":"draft"}`,
		))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-User-Id", "1")
		r.Header.Set("X-Actor-Id", "1")
		r.Header.Set("X-Auth-Request-User", "ARTEX")
		r.Header.Set("X-Tool", "program_policy_approve")
		r.AddCookie(&http.Cookie{Name: "artex_token", Value: "not-a-session"})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		assertPolicyResponse(t, w, 401)
	}
}

// Decision methods are storage primitives, not agent capabilities. Guard
// against accidentally adding a second direct API/tool caller.
func TestCompanyPolicyDecisionCallSites(t *testing.T) {
	fset := token.NewFileSet()
	for _, glob := range []string{"*.go", "../agent/*.go"} {
		files, err := filepath.Glob(glob)
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			t.Fatalf("missing production files for %s", glob)
		}
		for _, name := range files {
			if name == "company_policy.go" || strings.HasSuffix(name, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok {
					switch sel.Sel.Name {
					case "ApprovePolicyVersion", "RevokePolicyVersion", "WithPolicyOperator":
						t.Errorf("%s: additional policy decision entry point", fset.Position(sel.Pos()))
					}
				}
				return true
			})
		}
	}
}
