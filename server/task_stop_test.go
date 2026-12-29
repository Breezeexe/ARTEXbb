package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/sandbox"
	"github.com/Autumn-27/artex/traffic"
	"github.com/Autumn-27/norma/llm"
)

// Exercise the operator API with an isolated local database, no AI or runner.
func openStopWorkspace(t *testing.T, pg *db.DB) (*Server, http.Handler, string) {
	t.Helper()
	m := &Manager{pg: pg, tasks: map[string]*Task{}}
	m.LoadExisting()
	s := newAdmissionTestServer(m, func(*Task) bool { return false })
	s.engine.SetKillSwitchConfig(t.TempDir(), ExecPrivilege{})
	WithLocalWorkspace(netip.MustParseAddr("172.29.0.1"))(s)
	h := s.Handler()
	return s, h, openWorkspace(t, h)
}

type stopResponse struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	Reason      string `json:"stop_reason"`
	Paused      bool   `json:"paused"`
	Queued      bool   `json:"queued"`
	CompletedAt string `json:"completed_at"`
}

const stopRequest = `{"action":"stop"}`

func TestOperatorStopDequeuesAndSurvivesReopening(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	task, err := f.pg.CreateTask("queued", "local stop", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.pg.Enqueue(task.ID, "bootstrap"); err != nil {
		t.Fatal(err)
	}
	_, h, token := openStopWorkspace(t, f.pg)
	docPath := documentsPath(f.company)
	doc := readPolicyResponse[documentResponse](t, workspaceHTTP(t, h, workspaceRequest("POST", docPath, token, firstDocument), 201))
	path := fmt.Sprintf("/api/tasks/%d", task.ID)
	control := path + "/control"
	read := func(method, url, body string) stopResponse {
		t.Helper()
		w := workspaceHTTP(t, h, workspaceRequest(method, url, token, body), 200)
		return readPolicyResponse[stopResponse](t, w)
	}
	if before := read("GET", path, ""); before.Status != "queued" || !before.Queued {
		t.Fatalf("not queued before Stop: %+v", before)
	}
	want := stopResponse{ID: i64s(task.ID), Status: "stopped", Reason: "operator_stop"}
	if got := read("POST", control, stopRequest); got != want {
		t.Fatalf("Stop: %+v", got)
	}
	first := read("GET", path, "")
	if first.CompletedAt == "" {
		t.Fatal("Stop has no persisted end time")
	}
	_, h, token = openStopWorkspace(t, f.pg)
	if got := read("POST", control, stopRequest); got != want {
		t.Fatalf("duplicate Stop: %+v", got)
	}
	for _, action := range []string{"resume", "resume_planning"} {
		workspaceHTTP(t, h, workspaceRequest("POST", control, token, fmt.Sprintf(`{"action":%q}`, action)), 409)
	}
	want.CompletedAt = first.CompletedAt
	if got := read("GET", path, ""); got != want || got != first {
		t.Fatalf("reopened task: %+v, before reopening: %+v", got, first)
	}
	getDoc := workspaceRequest("GET", fmt.Sprintf("%s/%d", docPath, doc.ID), token, "")
	if got := readPolicyResponse[documentResponse](t, workspaceHTTP(t, h, getDoc, 200)); got != doc {
		t.Fatal("Stop changed a local document")
	}
}

func TestOperatorStopFencesQueuedActionsAndDelayedRetry(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	task, err := f.pg.CreateTask("queue", "local calls only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	store := f.pg.Exploration(task.ExplorationID)
	add := func(summary string) int64 {
		t.Helper()
		id, err := store.AddIntent(map[string]any{"summary": summary}, 1, nil, "human")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	done, retry, active, queued := add("saved"), add("retry"), add("unknown"), add("queued")
	// The simulated executor can only run after a real queue claim. Deliver
	// the delayed callback deterministically, not with a wall-clock sleep.
	calls := 0
	dispatch := func(id int64) string {
		t.Helper()
		token, err := store.ClaimIntentToken(id, "local")
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			calls++
		}
		return token
	}
	if err := store.SettleIntentClaim(done, dispatch(done), "done"); err != nil {
		t.Fatal(err)
	}
	if err := store.SettleIntentClaim(retry, dispatch(retry), "open"); err != nil {
		t.Fatal(err)
	}
	delayed := func() { dispatch(retry) }
	inFlight := dispatch(active)
	if calls != 3 || inFlight == "" {
		t.Fatal("local executor was not active before Stop")
	}
	_, h, token := openStopWorkspace(t, f.pg)
	path := fmt.Sprintf("/api/tasks/%d", task.ID)
	workspaceHTTP(t, h, workspaceRequest("POST", path+"/control", token, stopRequest), 200)
	delayed()
	dispatch(queued)
	if calls != 3 {
		t.Fatalf("new calls after confirmed Stop: %d", calls-3)
	}
	if err := store.SettleIntentClaim(active, inFlight, "done"); !errors.Is(err, db.ErrIntentClaimLost) {
		t.Fatalf("stale worker could turn an unknown outcome into success: %v", err)
	}
	if _, err := store.AddIntent(map[string]any{"summary": "new"}, 1, nil, "human"); !errors.Is(err, db.ErrTaskTerminal) {
		t.Fatalf("late enqueue: %v", err)
	}
	workspaceHTTP(t, h, workspaceRequest("POST", fmt.Sprintf("%s/intents/%d/rerun", path, retry), token, "{}"), 409)
	workspaceHTTP(t, h, workspaceRequest("POST", path+"/control", token, stopRequest), 200)
	for id, want := range map[int64]string{done: "done", retry: "stopped", queued: "stopped", active: "stopped"} {
		if node, err := store.GetNode(id); err != nil || node == nil || node.State != want {
			t.Errorf("intent %d: %+v, %v; want %s", id, node, err, want)
		}
	}
}

func TestOperatorStopKeepsResultsAndClosesPendingDecisions(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	task, err := f.pg.CreateTask("history", "keep results", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	id := i64s(task.ID)
	pending := func(call string) int64 {
		t.Helper()
		row, err := f.pg.CreateInterceptPending(0, 0, id, "worker", "local", []byte("{}"), "review",
			&db.InterceptAudit{RunID: "run", ToolUseID: call, Correlation: "exact"})
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	saved, active, waiting := pending("saved"), pending("active"), pending("waiting")
	for _, row := range []int64{saved, active} {
		if ok, err := f.pg.ResolveIntercept(row, "allowed", "allow", "reviewed", "human"); !ok || err != nil {
			t.Fatal("fixture approval failed", err)
		}
	}
	if err := f.pg.CompleteIntercept(saved, "run", "saved", "success", "local result", false); err != nil {
		t.Fatal(err)
	}
	_, h, token := openStopWorkspace(t, f.pg)
	workspaceHTTP(t, h, workspaceRequest("POST", "/api/tasks/"+id+"/control", token, stopRequest), 200)
	if _, err := f.pg.CreateInterceptPending(0, 0, id, "worker", "local", []byte("{}"), "late"); err == nil {
		t.Error("new request persisted after Stop")
	}
	if _, created, _ := f.pg.FindOrCreateTargetRequest(db.TargetRequest{Scope: db.TargetScopeRef{TaskID: task.ID}, Host: "fixture.invalid", Port: 443}); created {
		t.Error("new target approval persisted after Stop")
	}
	if ok, err := f.pg.ResolveIntercept(waiting, "allowed", "allow", "late", "human"); ok || err != nil {
		t.Errorf("pending request released after Stop: %v, %v", ok, err)
	}
	if err := f.pg.CompleteIntercept(active, "run", "active", "success", "late", false); err != nil {
		t.Fatal(err)
	}
	for row, want := range map[int64]string{saved: "success", active: "unknown", waiting: "not_executed"} {
		result, err := f.pg.GetInterceptDetail(row)
		if err != nil || result == nil || result.Audit == nil || result.Audit.ExecutionStatus != want {
			t.Errorf("decision %d: want %q; got %+v (%v)", row, want, result, err)
		} else if row == saved && result.Audit.Output != "local result" {
			t.Error("completed output lost")
		}
	}
	workspaceHTTP(t, h, workspaceRequest("POST", "/api/chat?task="+id, token, `{"message":"continue"}`), 409)
}

func TestOperatorStopRequiresConfirmedCleanup(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	task, err := f.pg.CreateTask("active", "stop runtime", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	s, h, token := openStopWorkspace(t, f.pg)
	id := i64s(task.ID)
	path := "/api/tasks/" + id
	// An unavailable runner must not turn a failed kill into confirmation.
	s.engine.SetSandbox(&recordingSandboxClient{}, sandbox.ModeRequired, t.TempDir())
	exec := s.engine.execContextFor(t.Context(), id)
	workspaceHTTP(t, h, workspaceRequest("POST", path+"/control", token, stopRequest), 409)
	if exec.Err() == nil {
		t.Fatal("active execution was not cancelled")
	}
	s, h, token = openStopWorkspace(t, f.pg)
	type state struct {
		Status  string `json:"status"`
		Pending bool   `json:"stop_cleanup_pending"`
	}
	read := func() state {
		return readPolicyResponse[state](t, workspaceHTTP(t, h, workspaceRequest("GET", path, token, ""), 200))
	}
	if got := read(); got.Status != "stopped" || !got.Pending {
		t.Fatalf("stop barrier or unconfirmed cleanup lost: %+v", got)
	}
	if _, err := f.pg.QueueTaskArchive(task.ID); !errors.Is(err, db.ErrTaskArchiveIneligible) {
		t.Errorf("archive while cleanup pending: %v", err)
	}
	if ctx := s.engine.execContextFor(t.Context(), id); ctx.Err() == nil {
		t.Error("reopening a stopped task issued a live execution context")
	}
	missing := &missingStopRunner{}
	s.engine.SetSandbox(missing, sandbox.ModeRequired, t.TempDir())
	workspaceHTTP(t, h, workspaceRequest("POST", path+"/control", token, stopRequest), 409)
	if !read().Pending {
		t.Fatal("missing worker with incomplete inventory was acknowledged")
	}
	runner := &stubSandboxClient{}
	s.engine.SetSandbox(runner, sandbox.ModeRequired, t.TempDir())
	for range 2 {
		workspaceHTTP(t, h, workspaceRequest("POST", path+"/control", token, stopRequest), 200)
	}
	if got := read(); got.Status != "stopped" || got.Pending || len(runner.kills) != 1 || runner.kills[0] != id {
		t.Fatalf("cleanup retry: %+v, kills=%v", got, runner.kills)
	}
}

func TestOperatorStopIncludesOnlyOwnedFollowUps(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	fixture := func() (*db.Task, *db.FindingRetest) {
		t.Helper()
		task, err := f.pg.CreateTask("owner", "stop follow-ups", nil, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		finding, err := f.pg.AddFinding(task.ID, 0, "local", "saved", "info", "local", "", "worker", nil)
		if err != nil {
			t.Fatal(err)
		}
		r, _, created, err := f.pg.CreateFindingRetest(t.Context(), finding, "")
		if err != nil || !created {
			t.Fatalf("local pending follow-up: %v", err)
		}
		return task, r
	}
	task, pending := fixture()
	other, independent := fixture()
	if ok, err := f.pg.StartFindingRetest(t.Context(), independent.ID); !ok || err != nil {
		t.Fatal(err)
	}
	s, h, token := openStopWorkspace(t, f.pg)
	var swept []string
	s.engine.localCleanup = func(dir string, _ ExecPrivilege) error {
		swept = append(swept, dir)
		return nil
	}
	stop := func(id int64) {
		workspaceHTTP(t, h, workspaceRequest("POST", "/api/tasks/"+i64s(id)+"/control", token, stopRequest), 200)
	}
	stop(task.ID)
	if want := filepath.Join(s.engine.killDataDir, "sessions", s.convBusyKey(*pending.ConversationID)); !slices.Contains(swept, want) {
		t.Errorf("missing local session cleanup: got %v, want %s", swept, want)
	}
	if ok, err := f.pg.StartFindingRetest(t.Context(), pending.ID); ok || err != nil {
		t.Errorf("pending follow-up started: %v, %v", ok, err)
	}
	if _, _, created, err := f.pg.CreateFindingRetest(t.Context(), pending.FindingID, "late"); created || !errors.Is(err, db.ErrTaskTerminal) {
		t.Errorf("new follow-up accepted: %v, %v", created, err)
	}
	if active, err := f.pg.ListActiveFindingRetests(t.Context()); err != nil || len(active) != 1 || active[0].ID != independent.ID {
		t.Errorf("expected only the other task to remain active: %+v, %v", active, err)
	}
	stop(other.ID)
	if got, err := f.pg.FindingRetestForConversation(t.Context(), *independent.ConversationID); err != nil || got == nil || got.Status != "stopped" {
		t.Errorf("running follow-up not stopped: %+v, %v", got, err)
	}
}

func TestOperatorStopRejectsRefreshAndDoesNotRewriteCompletion(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	active, err := f.pg.CreateTask("active", "local", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	finished, err := f.pg.CreateTask("finished", "local", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.pg.SetStatus(finished.ID, "done"); err != nil {
		t.Fatal(err)
	}
	id := i64s(active.ID)
	info := taskSandboxRunInfo(f.pg, t.TempDir(), id)
	if _, _, err := info.RefreshScope(t.Context()); err != nil {
		t.Fatal("local policy refresh failed before Stop", err)
	}
	_, h, token := openStopWorkspace(t, f.pg)
	workspaceHTTP(t, h, workspaceRequest("POST", "/api/tasks/"+id+"/control", token, stopRequest), 200)
	if _, _, err := info.RefreshScope(t.Context()); err == nil {
		t.Error("old execution received a fresh policy after Stop")
	}
	if won, err := f.pg.SetTerminalStatusGuarded(active.ID, "done", ""); err != nil || won {
		t.Errorf("late completion overwrote stop: %v, %v", won, err)
	}
	// A follow-up can outlive a completed run. Stop must fence it without
	// rewriting the earlier result, reason, or completion time.
	finding, err := f.pg.AddFinding(finished.ID, 0, "local", "completed", "info", "local", "", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	child, _, _, err := f.pg.CreateFindingRetest(t.Context(), finding, "")
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/tasks/" + i64s(finished.ID)
	read := func() stopResponse {
		return readPolicyResponse[stopResponse](t, workspaceHTTP(t, h, workspaceRequest("GET", path, token, ""), 200))
	}
	before := read()
	for range 2 {
		resp := readPolicyResponse[stopResponse](t, workspaceHTTP(t, h, workspaceRequest("POST", path+"/control", token, stopRequest), 200))
		if resp.Status != "done" || resp.Reason != db.EndReasonOperatorStop {
			t.Fatalf("stop response: %+v", resp)
		}
		_, h, token = openStopWorkspace(t, f.pg)
		if got := read(); got.Status != "done" || got.Reason != db.EndReasonOperatorStop || got.CompletedAt != before.CompletedAt {
			t.Fatalf("completion overwritten by Stop: %+v", got)
		}
	}
	if ok, err := f.pg.StartFindingRetest(t.Context(), child.ID); err != nil || ok {
		t.Fatalf("pending follow-up survived Stop: %v %v", ok, err)
	}
	if _, _, created, err := f.pg.CreateFindingRetest(t.Context(), finding, ""); created || !errors.Is(err, db.ErrTaskTerminal) {
		t.Fatalf("new follow-up accepted: %v %v", created, err)
	}
	workspaceHTTP(t, h, workspaceRequest("POST", path+"/control", token, `{"action":"resume"}`), 409)
}

type missingStopRunner struct{ stubSandboxClient }

func (*missingStopRunner) Kill(context.Context, string) (sandbox.KillResponse, error) {
	return sandbox.KillResponse{}, sandbox.ErrNotFound
}

func TestOperatorStopRemovesOwnedTriggersAndBrowser(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	task, err := f.pg.CreateTask("owner", "local", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.pg.CreateTask("independent", "local", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	s, h, token := openStopWorkspace(t, f.pg)
	s.triggerQ = map[string][]triggeredRun{"fixture": {
		{taskID: task.ID, sourceTaskIDs: []int64{task.ID}},
		{taskID: other.ID, sourceTaskIDs: []int64{other.ID}},
	}}
	// A second queue may already have merged these two sources when the
	// operator stops one. It has not yet started a conversation.
	batch := mergeAllRuns([]triggeredRun{
		{agentKey: "local", title: "keep", message: "retained", taskID: task.ID, sourceTaskIDs: []int64{task.ID}},
		{agentKey: "local", title: "discard", message: "stopped", taskID: other.ID, sourceTaskIDs: []int64{other.ID}, targetGate: true},
	})
	turn, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	s.chatCancel["active"] = cancel
	s.chatSources = map[string][]int64{"active": {task.ID}}
	id := i64s(task.ID)
	proxy, err := traffic.StartBrowserProxy(traffic.BrowserProxyConfig{Traffic: &traffic.Traffic{}, TaskID: id})
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	s.browser = &sharedBrowser{taskProxy: proxy, taskProxyTask: id, proxy: proxy.URL()}
	stop := func(taskID int64) {
		workspaceHTTP(t, h, workspaceRequest("POST", "/api/tasks/"+i64s(taskID)+"/control", token, stopRequest), 200)
	}
	stop(other.ID)
	// The test server's context is cancelled. Only the local admission
	// record is created; no provider or external endpoint is used.
	s.runTriggeredRun(batch)
	if convs, err := f.pg.ListConversations(); err != nil || len(convs) != 1 || convs[0].Title != "keep" || !convs[0].TargetGate {
		t.Errorf("pre-dispatch Stop lost the independent entry or weakened its gate: %v, %v", convs, err)
	}
	if turn.Err() != nil {
		t.Fatal("unrelated task canceled the active turn")
	}
	if got := s.triggerQ["fixture"]; len(got) != 1 || got[0].taskID != task.ID {
		t.Error("Stop did not selectively discard the queued trigger")
	}
	conn, err := net.DialTimeout("tcp", proxy.Addr(), time.Second)
	if err != nil {
		t.Fatalf("unrelated task closed the proxy: %v", err)
	}
	defer conn.Close()
	stop(task.ID)
	if turn.Err() == nil || !s.triggerSourcesBlocked([]int64{task.ID}) {
		t.Error("task-owned turn survived stop")
	}
	if len(s.triggerQ["fixture"]) != 0 {
		t.Error("retained queued trigger")
	}
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("retained browser connection: %v", err)
	}
}

func TestOperatorStopRetainsCleanupAcrossDeletedConversation(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	task, err := f.pg.CreateTask("cleanup", "local", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	finding, err := f.pg.AddFinding(task.ID, 0, "local", "saved", "info", "local", "", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	r, _, _, err := f.pg.CreateFindingRetest(t.Context(), finding, "")
	if err != nil {
		t.Fatal(err)
	}
	s, h, token := openStopWorkspace(t, f.pg)
	s.engine.SetSandbox(&recordingSandboxClient{}, sandbox.ModeRequired, t.TempDir())
	control := "/api/tasks/" + i64s(task.ID) + "/control"
	workspaceHTTP(t, h, workspaceRequest("POST", control, token, stopRequest), 409)
	if _, err := f.pg.Exec("DELETE FROM conversations WHERE id=$1", *r.ConversationID); err != nil {
		t.Fatal(err)
	}
	s, h, token = openStopWorkspace(t, f.pg)
	runner := &stubSandboxClient{}
	s.engine.SetSandbox(runner, sandbox.ModeRequired, t.TempDir())
	workspaceHTTP(t, h, workspaceRequest("POST", control, token, stopRequest), 200)
	if !slices.Contains(runner.kills, "retest-"+i64s(*r.ConversationID)) {
		t.Errorf("lost outstanding cleanup: %v", runner.kills)
	}
}

func TestOperatorStopAcceptsOnlyCompleteWorkerAbsence(t *testing.T) {
	runner := &missingStopRunner{}
	e := NewEngine(&Manager{})
	e.SetSandbox(runner, sandbox.ModeRequired, t.TempDir())
	runner.health = sandbox.HealthResponse{OK: true, Docker: true, InventoryStatus: sandbox.InventoryComplete, Workers: 1, TaskIDs: []string{"1"}}
	if err := e.killSandboxTask("1"); err == nil {
		t.Error("runner still lists task")
	}
	if err := e.killSandboxTask("2"); err != nil {
		t.Error("runner confirmed absence", err)
	}
}

// Simulate a different panel committing the barrier: the local worker is
// still live, and only the persisted check after backoff can prevent a retry.
func TestOperatorStopDuringWorkerBackoff(t *testing.T) {
	m, task, e := planningLoopFixture(t)
	old := m.pg.LLMRetryPolicy()
	t.Cleanup(func() { _ = m.pg.SetLLMRetryPolicy(old) })
	policy := old
	policy.Intent = db.RetryRule{Attempts: 2, IntervalMS: 500}
	if err := m.pg.SetLLMRetryPolicy(policy); err != nil {
		t.Fatal(err)
	}
	iid, err := task.Store.AddIntent(map[string]any{"summary": "compare local fixtures"}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	token, err := task.Store.ClaimIntentToken(iid, "work#1")
	if err != nil || token == "" {
		t.Fatal("claim", err)
	}
	intent, err := task.Store.GetNode(iid)
	if err != nil || intent == nil {
		t.Fatal("intent", err)
	}
	p := &planningLoopProvider{response: func(_ int, _ llm.CompletionRequest) (llm.Message, string, error) {
		return llm.Message{}, "", errors.New("local model error")
	}}
	worker := agent.NewWorker(p, "fixture-worker", t.TempDir(), nil, 100000, 4)
	worker.SetNonStreaming(func() bool { return true })
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		e.runIntent(t.Context(), task, "work#1", worker, intent, token, time.Now(), "", "")
	}()
	// First retry is the positive control. Wait for its call to finish.
	waitPlanning(t, 10*time.Second, func() bool { return p.calls.Load() >= 2 && e.ActiveLLMCalls(task.ID) == 0 })
	select {
	case <-finished:
		t.Fatal("worker exited before backoff")
	default:
	}
	if _, err := m.pg.StopTask(mustTaskID(t, task.ID)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
	case <-time.After(10 * time.Second):
		t.Fatal("worker did not stop")
	}
	if got := p.calls.Load(); got != 2 {
		t.Errorf("provider was called after Stop: %d calls, want 2", got)
	}
}

type noReplyBrowser struct{ cdpTransport }

func (noReplyBrowser) WriteMessage([]byte) error { return nil }
func (noReplyBrowser) Close() error              { return nil }
func TestOperatorStopDoesNotWaitForeverForBrowser(t *testing.T) {
	conn := &cdpConn{tr: noReplyBrowser{}, pending: map[int64]chan cdpReply{}, done: make(chan struct{})}
	b := &sharedBrowser{conn: conn}
	defer conn.Close()
	returned := make(chan struct{})
	go func() { b.Stop(); close(returned) }()
	select {
	case <-returned:
		select {
		case <-conn.Done():
		default:
			t.Fatal("browser connection still open")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("unresponsive browser blocked stop")
	}
}
