package server

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
)

func TestCodexAccountPowersChatTasksAndHostTools(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 fixture required")
	}
	dir := t.TempDir()
	const fixture = `
import json,sys,os
logged=False
for line in sys.stdin:
 m=json.loads(line);method=m['method'];p=m.get('params') or {};rid=m.get('id');result={}
 def emit(v): print(json.dumps(v),flush=True)
 if method=='initialize':result={'userAgent':'codex-test','codexHome':os.environ['CODEX_HOME']}
 elif method=='initialized':continue
 elif method=='config/read':result={'config':{'cli_auth_credentials_store':'ephemeral','forced_login_method':'chatgpt','model_provider':'openai','chatgpt_base_url':'https://chatgpt.com/backend-api/','openai_base_url':None,'model_providers':{}}}
 elif method=='account/login/start':result={'type':'chatgptDeviceCode','loginId':'login','verificationUrl':'https://auth.openai.com/codex/device','userCode':'ABCD-1234'}
 elif method=='account/read':
  if not logged:emit({'method':'account/login/completed','params':{'loginId':'login','success':True}});logged=True
  result={'account':{'type':'chatgpt','email':'fixture@example.invalid'},'userId':'fixture'}
 elif method=='model/list':result={'data':[{'model':'account-model','isDefault':True,'availableAccessPrograms':{'cyber':['standard','daybreakBlue'],'daybreakAvailability':'available'}}]}
 elif method=='thread/start':
  assert p['model']=='account-model' and p['allowProviderModelFallback']==False
  assert p['dynamicTools']==[] and p['isolatedDynamicTools']==True and p['sandbox']=='read-only'
  result={'model':'account-model','modelProvider':'openai','isolatedDynamicTools':True,'thread':{'id':'thread','ephemeral':True},'sandbox':{'type':'readOnly','networkAccess':False}}
 elif method=='turn/start':
  assert p['model']=='account-model' and p['cyberAccessProgram']=='daybreakBlue'
  host=json.loads(p['input'][0]['text']);tools=host.get('tools') or [];messages=host['messages']
  answer={'text':'Codex reply','tool_calls':[]}
  if len(tools)<=3 and any(t['name']=='set_goals' for t in tools) and not any(b['type']=='tool_result' for v in messages for b in v['content']):
   answer={'text':'','tool_calls':[{'id':'goal-call','name':'set_goals','arguments':json.dumps({'text':'Local Codex goal'})}]}
  emit({'id':rid,'result':{'turn':{'id':'turn'}}})
  emit({'method':'item/completed','params':{'threadId':'thread','turnId':'turn','item':{'type':'agentMessage','text':json.dumps(answer)}}})
  emit({'method':'turn/completed','params':{'threadId':'thread','turn':{'id':'turn','status':'completed'}}})
  continue
 elif method not in ('thread/unsubscribe','account/logout'):raise AssertionError(method)
 emit({'id':rid,'result':result})
`
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte("#!"+python+"\n"+fixture), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	f := newTargetScopeFixture(t)
	s := f.s
	WithLocalWorkspace(netip.MustParseAddr("172.29.0.1"))(s)
	h := s.Handler()
	token := openWorkspace(t, h)
	workspaceHTTP(t, h, workspaceRequest("POST", "/api/codex/login", token, `{}`), 200)
	w := workspaceHTTP(t, h, workspaceRequest("GET", "/api/codex/account", token, ""), 200)
	var status struct{ Revision string }
	if json.Unmarshal(w.Body.Bytes(), &status) != nil || status.Revision == "" {
		t.Fatal("not connected")
	}
	body := `{"revision":"` + status.Revision + `","model":"account-model","mode":"daybreakBlue"}`
	workspaceHTTP(t, h, workspaceRequest("POST", "/api/codex/selection", token, body), 200)
	t.Cleanup(s.workspace.codex.Close)
	oldID := int64(999)
	conversation := &db.Conversation{AgentKey: "mainagent", LLMProfileID: &oldID}
	chat := s.resolveChatAgent(conversation)
	if chat == nil {
		t.Fatal("chat not wired")
	}
	reply, err := chat.Chat(context.Background(), "mainagent", "conv-41", "Say hello", 2, 10*time.Second, false, func(db.Activity) {})
	if err != nil || !strings.Contains(reply, "Codex reply") {
		t.Fatalf("chat: %s %v", reply, err)
	}
	task := f.newTask(t)
	oldProfile, err := s.m.pg.SaveProfile(&db.LLMProfile{Name: "restored-retired-profile", Format: "openai", Model: "never-use", APIKey: "never-use"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.m.pg.Exec("UPDATE tasks SET llm_profile_id=$1,active_llm_profile_id=$1 WHERE id=$2", oldProfile, task.ID); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"goals", "planner", "worker", "mainagent", "custom"} {
		runtime := &taskLLMRuntime{s: s, taskID: task.ID, agentKey: role}
		got, _, _, err := runtime.Complete(t.Context(), llm.CompletionRequest{Messages: []llm.Message{llm.UserText("role request")}})
		if err != nil || got.Text() != "Codex reply" {
			t.Fatalf("%s: %v", role, err)
		}
	}
	goals, err := agent.DecomposeGoalsWithProvider(t.Context(), &taskLLMRuntime{s: s, taskID: task.ID, agentKey: "goals"}, s.m.dir, "Create a local goal", "", nil, task.Store, 0, false, 0, "", nil)
	if err != nil || len(goals) == 0 {
		t.Fatalf("host set_goals did not execute: %v", err)
	}
	judge, _, err := s.judgeProvider(999)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := judge.Complete(t.Context(), llm.CompletionRequest{Messages: []llm.Message{llm.UserText("judge")}}); err != nil {
		t.Fatal(err)
	}
	workspaceHTTP(t, h, workspaceRequest("POST", "/api/codex/logout", token, `{"revision":"`+status.Revision+`"}`), 200)
	if s.resolveChatAgent(conversation) != nil {
		t.Fatal("chat remains enabled after logout")
	}
	if _, _, _, err := judge.Complete(t.Context(), llm.CompletionRequest{Messages: []llm.Message{llm.UserText("late")}}); err == nil {
		t.Fatal("old account provider survived logout")
	}
}
