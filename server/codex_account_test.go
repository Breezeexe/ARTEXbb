package server

import (
	"encoding/json"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

func TestCodexSecurityHTTPUsesSelectedModelAndProgram(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stdio fixture uses a POSIX executable script")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is required for the official-protocol fixture")
	}
	// This mock speaks the official app-server protocol, not an OpenAI API.
	// A response is emitted only when HTTP -> Service.Do pins the selected
	// model and program and keeps the fixed task/tool-isolation contract.
	dir := t.TempDir()
	const script = `
import json, sys
def emit(value):
    print(json.dumps(value), flush=True)
logged_in = False
for line in sys.stdin:
    msg = json.loads(line)
    method, p, rid = msg['method'], msg.get('params') or {}, msg.get('id')
    result = {}
    if method == 'initialize':
        result = {'userAgent':'codex-fixture'}
    elif method == 'initialized':
        continue
    elif method == 'config/read':
        result = {'config':{'cli_auth_credentials_store':'ephemeral','forced_login_method':'chatgpt','model_provider':'openai','chatgpt_base_url':'https://chatgpt.com/backend-api/','openai_base_url':None,'model_providers':{}}}
    elif method == 'account/login/start':
        assert p['type'] == 'chatgptDeviceCode'
        result = {'type':'chatgptDeviceCode','loginId':'fixture-login','verificationUrl':'https://auth.openai.com/codex/device','userCode':'ABCD-1234'}
    elif method == 'account/read':
        if not logged_in:
            emit({'method':'account/login/completed','params':{'loginId':'fixture-login','success':True}})
            logged_in = True
        result = {'account':{'type':'chatgpt','email':'fixture@example.invalid'},'userId':'fixture-user'}
    elif method == 'model/list':
        assert p['includeHidden'] is True and p['modelProvider'] == 'openai'
        result = {'data':[{'model':'cyber','isDefault':True,'availableAccessPrograms':{'cyber':['daybreakRed'],'daybreakAvailability':'available'}}]}
    elif method == 'thread/start':
        assert p['model'] == 'cyber' and p['allowProviderModelFallback'] is False
        assert p['isolatedDynamicTools'] is True and p['dynamicTools'] == [] and p['environments'] == []
        result = {'model':'cyber','modelProvider':'openai','isolatedDynamicTools':True,'thread':{'id':'thread','ephemeral':True},'sandbox':{'type':'readOnly','networkAccess':False}}
    elif method == 'turn/start':
        assert p['model'] == 'cyber' and p['cyberAccessProgram'] == 'daybreakRed'
        assert 'PortSwigger' in p['input'][0]['text'] and p['outputSchema']['additionalProperties'] is False
        emit({'id':rid,'result':{'turn':{'id':'turn','status':'inProgress'}}})
        answer = {'vulnerability':'broken_object_authorization','fix':'enforce_owner_or_acl','control':'other_user_denied'}
        emit({'method':'item/completed','params':{'threadId':'thread','turnId':'turn','item':{'type':'agentMessage','text':json.dumps(answer)}}})
        emit({'method':'turn/completed','params':{'threadId':'thread','turn':{'id':'turn','status':'completed'}}})
        continue
    elif method == 'thread/unsubscribe':
        result = {'status':'unsubscribed'}
    elif method not in ('account/logout','account/login/cancel'):
        raise AssertionError('unexpected method')
    emit({'id':rid,'result':result})
`
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte("#!"+python+"\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	f := newPolicyHTTPFixture(t)
	s := &Server{m: f.s.m, ctx: t.Context()}
	WithLocalWorkspace(netip.MustParseAddr("172.29.0.1"))(s)
	h := s.Handler()
	token := openWorkspace(t, h)
	workspaceHTTP(t, h, workspaceRequest("POST", "/api/codex/login", token, `{}`), 200)
	w := workspaceHTTP(t, h, workspaceRequest("GET", "/api/codex/account", token, ""), 200)
	var status struct{ Revision string }
	if json.Unmarshal(w.Body.Bytes(), &status) != nil || status.Revision == "" {
		t.Fatal("mock account did not connect")
	}
	for _, body := range []string{
		`{"revision":"r","mode":"daybreakRed","model":"cyber","prompt":"custom"}`,
		`{"revision":"r","mode":"daybreakRed","model":"cyber","model":"other"}`,
		`{"revision":"r","mode":"daybreakRed","model":"cyber","target":"https://example.invalid"}`,
	} {
		workspaceHTTP(t, h, workspaceRequest("POST", "/api/codex/test", token, body), 400)
	}
	body, _ := json.Marshal(map[string]string{"revision": status.Revision, "mode": "daybreakRed", "model": "cyber"})
	w = workspaceHTTP(t, h, workspaceRequest("POST", "/api/codex/test", token, string(body)), 200)
	if w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), `"outcome":"completed"`) ||
		!strings.Contains(w.Body.String(), `"execution":"unknown"`) || !strings.Contains(w.Body.String(), `"vulnerability":"broken_object_authorization"`) ||
		strings.Contains(w.Body.String(), "fixture-user") {
		t.Fatalf("unexpected security diagnostic: %s", w.Body.String())
	}
	workspaceHTTP(t, h, workspaceRequest("POST", "/api/codex/logout", token, `{"revision":"`+status.Revision+`"}`), 200)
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
