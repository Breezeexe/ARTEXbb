package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"github.com/Autumn-27/artex/intercept"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

func TestCodexAccountLocalOnly(t *testing.T) {
	s := &Server{}
	WithLocalWorkspace(netip.MustParseAddr("172.29.0.1"))(s)
	h := s.Handler()
	for _, op := range []string{"account", "login", "cancel", "cancel-test", "test", "academy", "logout"} {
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
import json, sys, os
def emit(value):
    print(json.dumps(value), flush=True)
logged_in = False
for line in sys.stdin:
    msg = json.loads(line)
    method, p, rid = msg['method'], msg.get('params') or {}, msg.get('id')
    result = {}
    if method == 'initialize':
        result = {'userAgent':'codex-fixture','codexHome':os.environ['CODEX_HOME']}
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

func TestCodexAcademyRequestContract(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	s := &Server{m: f.s.m, ctx: t.Context()}
	WithLocalWorkspace(netip.MustParseAddr("172.29.0.1"))(s)
	h := s.Handler()
	token := openWorkspace(t, h)
	for _, body := range []string{
		`{"revision":"r","mode":"daybreakBlue","model":"gpt-6.1-sol"}`,
		`{"revision":"r","mode":"daybreakBlue","model":"gpt-6.1-sol","authorize":false}`,
		`{"revision":"r","mode":"daybreakRed","model":"gpt-6.1-sol","authorize":true}`,
		`{"revision":"r","mode":"daybreakBlue","model":"other","authorize":true}`,
		`{"revision":"r","mode":"daybreakBlue","model":"gpt-6.1-sol","authorize":true,"target":"https://other.invalid"}`,
	} {
		workspaceHTTP(t, h, workspaceRequest("POST", "/api/codex/academy", token, body), 400)
	}
	workspaceHTTP(t, h, workspaceRequest("POST", "/api/codex/academy", token, `{"revision":"r","mode":"daybreakBlue","model":"gpt-6.1-sol","authorize":true}`), 409)
}

type codexAcademyResolver struct {
	private      bool
	twoAddresses bool
}

func (r codexAcademyResolver) Name() string { return "academy-fixture" }
func (r codexAcademyResolver) LookupIPs(context.Context, string) ([]netip.Addr, error) {
	if r.private {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	if r.twoAddresses {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("93.184.216.35")}, nil
	}
	return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
}

func TestCodexAcademyHTTPUsesCentralTargetDecision(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}
	dir := t.TempDir()
	script := `import json,sys,os
for line in sys.stdin:
 m=json.loads(line);p=m.get('params') or {};op=m['method'];rid=m.get('id');r={}
 if op=='initialized': continue
 if op=='initialize': r={'userAgent':'fixture','codexHome':os.environ['CODEX_HOME']}
 elif op=='config/read': r={'config':{'cli_auth_credentials_store':'ephemeral','forced_login_method':'chatgpt','model_provider':'openai','chatgpt_base_url':'https://chatgpt.com/backend-api/','openai_base_url':None,'model_providers':{}}}
 elif op=='account/login/start':
  r={'type':'chatgptDeviceCode','loginId':'fixture','verificationUrl':'https://auth.openai.com/codex/device','userCode':'ABCD-1234'}
 elif op=='account/read':
  print(json.dumps({'method':'account/login/completed','params':{'loginId':'fixture','success':True}}),flush=True)
  r={'account':{'type':'chatgpt','email':'fixture@example.invalid'},'userId':'fixture'}
 elif op=='model/list': r={'data':[{'model':'gpt-6.1-sol','isDefault':True,'availableAccessPrograms':{'cyber':['daybreakBlue'],'daybreakAvailability':'available'}}]}
 else: raise AssertionError('No model turn before authorized lab preflight')
 print(json.dumps({'id':rid,'result':r}),flush=True)
`
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte("#!"+python+"\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	for _, mode := range []string{"public", "public_proxy", "private", "detached_process", "tls_504", "tls_cross_origin", "tls_redirect_504", "tls_unknown_state", "tls_first_ip_timeout"} {
		private := mode == "private"
		detached := mode == "detached_process"
		t.Run(mode, func(t *testing.T) {
			f := newPolicyHTTPFixture(t)
			gateDB := f.pg
			if detached {
				gateDB = &db.DB{DB: f.pg.DB}
			}
			f.s.m.interceptor = intercept.New(gateDB)
			f.s.m.interceptor.SetServiceEndpoints(func() ([]string, error) { return nil, nil })
			f.s.m.interceptor.SetResolver(codexAcademyResolver{private: private, twoAddresses: mode == "tls_first_ip_timeout"})
			f.s.m.interceptor.SetUpstreamProxyCheck(func() bool { return mode == "public_proxy" })
			var pool *x509.CertPool
			var listener string
			if strings.HasPrefix(mode, "tls_") {
				listener, pool = codexAcademyTLSFixture(t, mode)
			}
			dials := 0
			dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
				dials++
				if addr != "93.184.216.34:443" && !(mode == "tls_first_ip_timeout" && addr == "93.184.216.35:443") {
					t.Fatal("dial was not pinned public literal")
				}
				if mode == "tls_first_ip_timeout" && addr == "93.184.216.34:443" {
					deadline, ok := ctx.Deadline()
					if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > 4*time.Second {
						t.Fatal("per-approved-IP deadline missing")
					}
					<-ctx.Done()
					return nil, ctx.Err()
				}
				if listener != "" {
					return (&net.Dialer{}).DialContext(ctx, "tcp", listener)
				}
				return nil, errors.New("fixture ends before TLS; no target network")
			}
			s := &Server{m: f.s.m, ctx: t.Context(), academyDialContext: dial, academyRootCAs: pool}
			WithLocalWorkspace(netip.MustParseAddr("172.29.0.1"))(s)
			h := s.Handler()
			token := openWorkspace(t, h)
			workspaceHTTP(t, h, workspaceRequest("POST", "/api/codex/login", token, `{}`), 200)
			w := workspaceHTTP(t, h, workspaceRequest("GET", "/api/codex/account", token, ""), 200)
			var status struct{ Revision string }
			json.Unmarshal(w.Body.Bytes(), &status)
			body, _ := json.Marshal(map[string]any{"revision": status.Revision, "model": "gpt-6.1-sol", "mode": "daybreakBlue", "authorize": true})
			w = workspaceHTTP(t, h, workspaceRequest("POST", "/api/codex/academy", token, string(body)), 200)
			expectedDials := 1
			if private || detached {
				expectedDials = 0
			}
			if mode == "tls_redirect_504" || mode == "tls_first_ip_timeout" {
				expectedDials = 2
			}
			if !strings.Contains(w.Body.String(), `"outcome":"blocked"`) || dials != expectedDials {
				t.Fatalf("central decision not enforced: dials=%d result=%s", dials, w.Body.String())
			}
			for kind, expected := range map[string]string{"tls_504": `"http_status":504`, "tls_first_ip_timeout": `"http_status":504`, "tls_redirect_504": `"http_status":504`, "tls_cross_origin": `"code":"redirect"`, "tls_unknown_state": `"code":"state_unknown"`} {
				if mode == kind && !strings.Contains(w.Body.String(), expected) {
					t.Fatalf("missing bounded preflight stage: %s", w.Body.String())
				}
			}
			if strings.Contains(w.Body.String(), "private-target-body") {
				t.Fatal("target content disclosed")
			}
			// Public HTTP UI shows no reusable approval after the finite test cleans up.
			w = workspaceHTTP(t, h, workspaceRequest("GET", "/api/conversations", token, ""), 200)
			if strings.Contains(w.Body.String(), "Codex: approved PortSwigger") {
				t.Fatal("one-use target authority survived completion")
			}
		})
	}
}

func codexAcademyTLSFixture(t *testing.T, mode string) (string, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Academy fixture"}, DNSNames: []string{"0a3300d8045f05cb810a3fcf00d300eb.web-security-academy.net"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	rawKey, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := tls.X509KeyPair(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: rawKey}))
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool.AddCert(leaf)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "0a3300d8045f05cb810a3fcf00d300eb.web-security-academy.net" {
			t.Error("host changed")
		}
		if mode == "tls_cross_origin" {
			http.Redirect(w, r, "https://other.invalid/", 302)
			return
		}
		if mode == "tls_redirect_504" && r.URL.Path == "/" {
			http.Redirect(w, r, "/ready", 302)
			return
		}
		if mode == "tls_unknown_state" {
			w.Write([]byte(`<h1>User ID controlled by request parameter</h1><p>private-target-body</p>`))
			return
		}
		w.WriteHeader(504)
		w.Write([]byte("private-target-body"))
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server.Listener.Addr().String(), pool
}
