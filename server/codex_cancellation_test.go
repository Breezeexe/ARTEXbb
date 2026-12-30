package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestCodexCancellationHTTPPreservesAccount(t *testing.T) {
	for _, disconnect := range []bool{false, true} {
		t.Run(map[bool]string{false: "explicit cancel", true: "page disconnect"}[disconnect], func(t *testing.T) {
			python, err := exec.LookPath("python3")
			if err != nil {
				t.Skip("python3 required for official stdio fixture")
			}
			dir := t.TempDir()
			ready := filepath.Join(dir, "ready")
			script := `import json,sys,os
from pathlib import Path
logged_in=False;turns=0
def emit(v): print(json.dumps(v),flush=True)
for line in sys.stdin:
 m=json.loads(line);op=m['method'];p=m.get('params') or {};rid=m.get('id');r={}
 if op=='initialized': continue
 if op=='initialize': r={'userAgent':'fixture','codexHome':os.environ['CODEX_HOME']}
 elif op=='config/read': r={'config':{'cli_auth_credentials_store':'ephemeral','forced_login_method':'chatgpt','model_provider':'openai','chatgpt_base_url':'https://chatgpt.com/backend-api/','openai_base_url':None,'model_providers':{}}}
 elif op=='account/login/start':
  assert not logged_in
  r={'type':'chatgptDeviceCode','loginId':'login','verificationUrl':'https://auth.openai.com/codex/device','userCode':'ABCD-1234'}
 elif op=='account/read':
  if not logged_in: emit({'method':'account/login/completed','params':{'loginId':'login','success':True}});logged_in=True
  r={'account':{'type':'chatgpt','email':'fixture@example.invalid'},'userId':'fixture-user'}
 elif op=='model/list': r={'data':[{'model':'general','isDefault':True,'availableAccessPrograms':{'cyber':['standard'],'daybreakAvailability':'unavailableForModel'}}]}
 elif op=='thread/start':
  turns+=1;r={'model':'general','modelProvider':'openai','isolatedDynamicTools':True,'thread':{'id':'thread-'+str(turns),'ephemeral':True},'sandbox':{'type':'readOnly','networkAccess':False}}
 elif op=='turn/start':
  emit({'id':rid,'result':{'turn':{'id':'turn-'+str(turns)}}})
  if turns==1: Path(` + strconv.Quote(ready) + `).write_text('ready')
  else:
   emit({'method':'item/completed','params':{'threadId':'thread-'+str(turns),'turnId':'turn-'+str(turns),'item':{'type':'agentMessage','text':'4'}}})
   emit({'method':'turn/completed','params':{'threadId':'thread-'+str(turns),'turn':{'id':'turn-'+str(turns),'status':'completed'}}})
  continue
 elif op=='turn/interrupt':
  assert p=={'threadId':'thread-1','turnId':'turn-1'}
  emit({'method':'turn/completed','params':{'threadId':'thread-1','turn':{'id':'turn-1','status':'interrupted'}}})
 elif op=='thread/unsubscribe': r={'status':'unsubscribed'}
 else: raise AssertionError('unexpected method: '+op)
 emit({'id':rid,'result':r})
`
			if err := os.WriteFile(filepath.Join(dir, "codex"), []byte("#!"+python+"\n"+script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir)
			f := newPolicyHTTPFixture(t)
			s := &Server{m: f.s.m, ctx: t.Context()}
			WithLocalWorkspace(netip.MustParseAddr("172.29.0.1"))(s)
			t.Cleanup(s.workspace.codex.Close)
			h := s.Handler()
			token := openWorkspace(t, h)
			workspaceHTTP(t, h, workspaceRequest("POST", "/api/codex/login", token, `{}`), 200)
			w := workspaceHTTP(t, h, workspaceRequest("GET", "/api/codex/account", token, ""), 200)
			var account struct{ State, Revision, Answer string }
			if json.Unmarshal(w.Body.Bytes(), &account) != nil || account.State != "connected" {
				t.Fatal("fixture account did not connect")
			}
			body := `{"revision":"` + account.Revision + `","model":"general","mode":"standard","run_id":"first"}`
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				w := httptest.NewRecorder()
				h.ServeHTTP(w, workspaceRequest("POST", "/api/codex/test", token, body).WithContext(ctx))
				done <- w
			}()
			deadline := time.Now().Add(5 * time.Second)
			for {
				if _, err := os.Stat(ready); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("fixture turn did not start")
				}
				time.Sleep(5 * time.Millisecond)
			}
			if disconnect {
				cancel()
			} else {
				stop := `{"revision":"` + account.Revision + `","run_id":"first"}`
				workspaceHTTP(t, h, workspaceRequest("POST", "/api/codex/cancel-test", token, `{"revision":"stale","run_id":"first"}`), 409)
				workspaceHTTP(t, h, workspaceRequest("POST", "/api/codex/cancel-test", token, `{"revision":"`+account.Revision+`","run_id":"another"}`), 409)
				workspaceHTTP(t, h, workspaceRequest("POST", "/api/codex/cancel-test", token, `{"revision":"`+account.Revision+`","run_id":"first","mode":"standard"}`), 400)
				w := workspaceHTTP(t, h, workspaceRequest("POST", "/api/codex/cancel-test", token, stop), 200)
				var stopped struct{ State, Revision, Answer string }
				if json.Unmarshal(w.Body.Bytes(), &stopped) != nil || stopped.State != "connected" || stopped.Revision != account.Revision || stopped.Answer != "" {
					t.Fatal("cancelled the account instead of the test")
				}
			}
			select {
			case w := <-done:
				var result struct {
					State, Answer string
					Diagnostic    any
				}
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.State != "connected" || result.Answer != "" || result.Diagnostic != nil {
					t.Fatalf("cancelled result leaked or account lost: %d %s", w.Code, w.Body)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("old HTTP run survived cancellation")
			}
			w = workspaceHTTP(t, h, workspaceRequest("POST", "/api/codex/test", token, `{"revision":"`+account.Revision+`","model":"general","mode":"standard","run_id":"next"}`), 200)
			if json.Unmarshal(w.Body.Bytes(), &account) != nil || account.State != "connected" || account.Answer != "4" {
				t.Fatalf("next test failed without a new login: %s", w.Body)
			}
		})
	}
}
