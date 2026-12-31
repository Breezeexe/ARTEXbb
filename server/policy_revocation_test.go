package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/guard"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/sandbox"
)

// Capture a real task-scoped tool and its context before placing the call on
// hold. Only the runner is fake; no network, agent or process is started.
func queuedPolicyCall(t *testing.T, f *policyHTTPFixture, taskID int64) func(wantCalls int) {
	t.Helper()
	id := strconv.FormatInt(taskID, 10)
	// This fixture queues local-only MCP metadata. Versioned network grants
	// deliberately cannot be exported to a detached runner.
	info := taskSandboxRunInfo(f.pg, t.TempDir(), id)
	ctx := mcpWorkerContext(t, agent.SandboxRunInfo{TaskID: info.TaskID, TaskDir: info.TaskDir, CheckDispatch: info.CheckDispatch})
	runner := &testTaskMCPRunner{}
	client := &taskMCPClient{runner: runner, taskID: id, name: "fixture", timeout: 1000}
	tools, err := client.Tools(ctx)
	if err != nil || len(tools) != 1 {
		t.Fatalf("discover fixture before queueing: %v", err)
	}
	return func(wantCalls int) {
		t.Helper()
		runner.requests = nil
		result, err := tools[0].Call(ctx, json.RawMessage(`{}`), nil)
		if len(runner.requests) != wantCalls || (err != nil || result.IsError) != (wantCalls == 0) {
			t.Fatalf("runner calls=%d, want %d; failed=%v, err=%v", len(runner.requests), wantCalls, result.IsError, err)
		}
	}
}

func TestPolicyRevocationLegacyQueue(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	task, err := f.pg.CreateTaskWithOptions("local fixture", "local fixture", db.TaskCreateOptions{CompanyIDs: []int64{f.company}})
	if err != nil {
		t.Fatal(err)
	}
	process := queuedPolicyCall(t, f, task.ID)
	process(1)
	v := createTestHTTPPolicy(t, f)
	path := policyPath(f.company, policySuffix(v.PolicyVersionID))
	f.expect(t, 200, "POST", path+"/approve", policyApproveBody)
	f.expect(t, 200, "POST", path+"/revoke", policyRevokeBody)
	process(0)
}

// A trigger can already be queued, merged, or registered as a chat turn
// when the operator revokes its source. Use only a local, text-only provider.
func TestPolicyRevocationTriggeredTurns(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	makeFire := func(owner int64, title string) (triggeredRun, string) {
		t.Helper()
		version := saveReviewedPolicy(t, f, owner, "Scope: "+title).PolicyVersionID
		approveReportRules(t, f, owner, version)
		id := policyTask(t, f, owner, version)
		return triggeredRun{agentKey: "assistant", title: title, message: title,
			taskID: id, sourceTaskIDs: []int64{id}}, policyPath(owner, policySuffix(version)) + "/revoke"
	}
	source, revoke := makeFire(f.company, "First")
	other, _ := makeFire(f.other, "Other")
	source.targetGate = true
	batch := mergeAllRuns([]triggeredRun{source, other})
	s := newAdmissionTestServer(&Manager{pg: f.pg, dir: t.TempDir()}, nil)
	s.ctx = t.Context()
	probe := newScopeProbeProvider()
	probe.turn.Store(1) // skip the probe's optional tool request
	s.chatAgent = agent.NewChatAgent(probe, "fixture", s.m.dir, nil, 10000)
	s.runTriggeredRun(source)
	active := probe.first(t)
	if !active.ok || active.scope.CheckPolicy(t.Context()) != nil {
		t.Fatal("approved control was not admitted")
	}
	conv, err := f.pg.GetConversation(active.scope.ConversationID)
	if err != nil || conv == nil {
		t.Fatalf("control conversation: %v", err)
	}
	if err := f.pg.CheckConversationPolicy(t.Context(), conv.ID); err != nil {
		t.Fatal("original conversation rejected:", err)
	}
	waiting := openTargetRow(t, f.pg, db.TargetScopeRef{ConversationID: conv.ID}, "queued.example.test")
	ic := intercept.New(f.pg)
	resolver := &policyResolver{}
	ic.SetResolver(resolver)
	ic.SetDerivedExemptions(func() []string { return nil })
	before := probe.turn.Load()
	f.expect(t, 200, "POST", revoke, policyRevokeBody)
	if !errors.Is(f.pg.CheckConversationPolicy(t.Context(), conv.ID), db.ErrTaskPolicy) {
		t.Error("stored conversation lost its source policy")
	}
	if err := ic.Decide(waiting, true, "operator", ""); err == nil || resolver.calls != 0 {
		t.Errorf("stale conversation approval: lookups=%d err=%v", resolver.calls, err)
	}
	if row, err := f.pg.GetInterceptPending(waiting); err != nil || row == nil || row.Status != "denied" {
		t.Errorf("stale conversation approval was not denied: %v", err)
	}
	s.runTriggeredRun(source)
	if rows, err := f.pg.ListConversations(); err != nil || len(rows) != 1 {
		t.Errorf("revoked entry created a conversation: count=%d err=%v", len(rows), err)
	}
	// A second turn may already have passed queue admission.
	s.runConversationSync(conv, "pending", s.convBusyKey(conv.ID), source.sourceTaskIDs)
	// A manual continuation after reopening carries no in-memory queue IDs.
	// Turning off interactive prompts must not discard the persisted veto.
	off := false
	reopened, err := f.pg.UpdateConversation(conv.ID, db.ConversationPatch{TargetGate: &off})
	if err != nil || reopened == nil || reopened.TargetGate {
		t.Fatalf("reopen local conversation: %v", err)
	}
	messages := fmt.Sprintf("/api/conversations/%d/messages", conv.ID)
	if code := f.request("POST", messages, f.token, `{"message":"follow-up"}`, nil).Code; code != http.StatusConflict {
		t.Errorf("revoked continuation: got HTTP %d, want 409", code)
	}
	if code := f.request("GET", messages, f.token, "", nil).Code; code != http.StatusOK {
		t.Errorf("read history after revocation: got HTTP %d, want 200", code)
	}
	s.runConversation(reopened, "follow-up", s.convBusyKey(reopened.ID), "follow-up")
	s.conversationWG.Wait()
	if calls := probe.turn.Load() - before; calls != 0 {
		t.Errorf("provider calls after revocation: %d", calls)
	}
	if active.scope.CheckPolicy(t.Context()) == nil {
		t.Error("previously captured scope still accepted a revoked source")
	}
	s.runTriggeredRun(batch)
	rows, err := f.pg.ListConversations()
	if err != nil || len(rows) != 2 {
		t.Fatalf("mixed batch: count=%d err=%v", len(rows), err)
	}
	for _, row := range rows {
		if row.ID != conv.ID && (row.Title != other.title || !row.TargetGate) {
			t.Error("mixed batch retained revoked data or relaxed the gate")
		}
	}
	if calls := probe.turn.Load() - before; calls != 1 {
		t.Errorf("independent program: got %d calls, want 1", calls)
	}
	if err := f.pg.Close(); err != nil {
		t.Fatal(err)
	}
	if probe.first(t).scope.CheckPolicy(t.Context()) == nil {
		t.Error("source policy storage failure did not block the turn")
	}
}

// No autonomous launch API: seed the persisted binding directly, without
// converting any legacy task or inferring its owner from a scope list.
func policyTask(t *testing.T, f *policyHTTPFixture, company, version int64) int64 {
	t.Helper()
	var id int64
	if err := f.pg.QueryRow(`
WITH e AS (INSERT INTO public.explorations(goal) VALUES ('local') RETURNING id)
INSERT INTO public.tasks(description, goal, exploration_id, company_id, policy_version_id)
SELECT 'fixture', 'local', e.id, $1, $2 FROM e RETURNING id`, company, version).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestPolicyRevocationQueuedAction(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	approve := func(owner int64, source string) int64 {
		t.Helper()
		id := saveReviewedPolicy(t, f, owner, source).PolicyVersionID
		approveReportRules(t, f, owner, id)
		return id
	}
	old := approve(f.company, "Scope: First")
	prior := queuedPolicyCall(t, f, policyTask(t, f, f.company, old))
	current := approve(f.company, "Scope: Second")
	prior(0) // Superseded, though its own approval is still in the audit history.
	other := approve(f.other, "Scope: Independent")
	unrelated := queuedPolicyCall(t, f, policyTask(t, f, f.other, other))
	id := policyTask(t, f, f.company, current)
	pending := queuedPolicyCall(t, f, id)
	saveReviewedPolicy(t, f, f.company, "Scope: Pending")
	pending(1) // A draft alone does not displace approval.
	report := plainAgentDraft(t, f, f.company, "Local draft")
	path := policyPath(f.company, policySuffix(current))
	f.expect(t, 200, "POST", path+"/revoke", policyRevokeBody)
	pending(0)
	prior(0)
	unrelated(1)
	if _, err := taskSandboxRunInfoChecked(f.pg, t.TempDir(), strconv.FormatInt(id, 10)); err == nil {
		t.Fatal("fresh execution accepted a revoked revision")
	}
	f.expect(t, 409, "POST", path+"/approve", policyApproveBody)
	if got := newestReport(t, f, f.company); got != report {
		t.Fatal("revocation changed a local document")
	}
	draftPath := fmt.Sprintf("%s/%d", reportsPath(f.company), report.ID)
	f.expect(t, 200, "PUT", draftPath, `{"expected_revision":1,"markdown":"Edited offline"}`)
	if got := newestReport(t, f, f.company); got.ID != report.ID || got.Markdown != "Edited offline" {
		t.Fatal("operator could not continue editing the local draft")
	}
	v := readPolicyResponse[policyDetail](t, f.expect(t, 200, "GET", path, ""))
	if v.Status != "revoked" || len(v.Decisions) != 2 || v.Decisions[0].Status != "approved" || v.Decisions[1].Status != "revoked" {
		t.Fatal("lost the original decision or the terminal revocation")
	}
	approve(f.company, "Scope: Replacement")
	pending(0)
	if err := f.pg.Close(); err != nil {
		t.Fatal(err)
	}
	unrelated(0) // A previously successful check cannot cover an outage.
}

func TestPolicyRevocationDispatch(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	v := saveReviewedPolicy(t, f, f.company, "Scope: queue.example.test\nScope: 93.184.216.7")
	path := policyPath(f.company, policySuffix(v.PolicyVersionID))
	f.expect(t, 200, "POST", path+"/approve", policyApproveBody)
	id := policyTask(t, f, f.company, v.PolicyVersionID)
	row, err := f.pg.GetTask(id)
	if err != nil {
		t.Fatal(err)
	}
	ic := intercept.New(f.pg)
	ic.SetDerivedExemptions(func() []string { return nil })
	// Current program approval alone does not grant these mock targets.
	if _, _, err := ic.SetExemptions([]db.TargetExemption{
		{Host: "queue.example.test", Port: 443}, {Host: "93.184.216.7", Port: 443},
	}, "fixture"); err != nil {
		t.Fatal(err)
	}
	task := taskFromPG(row, f.pg.Exploration(row.ExplorationID), ic)
	// Revocation is mandatory even when interactive target prompts are off.
	scope := task.targetScope(0)
	ctx := intercept.WithTargetScope(t.Context(), scope)
	input := []byte(`{"url":"https://queue.example.test/"}`)
	const address = "93.184.216.7:443"
	calls := 0
	opened := errors.New("fixture called")
	dial := intercept.PinnedDialerVia("WebFetch", true, func(context.Context, string, string) (net.Conn, error) {
		calls++
		return nil, opened
	})
	hop, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+address+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	check := func(wantBlock bool) {
		t.Helper()
		for _, g := range []*guard.Guard{task.Guard, task.TargetGuard} {
			block, _, _ := g.Hooks().PreToolUse(ctx, "WebFetch", input)
			if block != wantBlock {
				t.Errorf("guard blocked=%t, want %t", block, wantBlock)
			}
		}
		calls = 0
		_, err := dial(ctx, "tcp", address)
		if wantBlock && (err == nil || calls != 0) || !wantBlock && (err != opened || calls != 1) {
			t.Errorf("dial calls=%d, err=%v, want blocked=%t", calls, err, wantBlock)
		}
		if err := intercept.RedirectCheck("WebFetch")(hop, []*http.Request{hop}); (err != nil) != wantBlock {
			t.Errorf("redirect: %v, want blocked=%t", err, wantBlock)
		}
		if err := intercept.LookupAllowed(ctx, "queue.example.test"); (err != nil) != wantBlock {
			t.Errorf("lookup policy: %v, want blocked=%t", err, wantBlock)
		}
	}
	check(false)
	// Revoke while an earlier decision is waiting for its final hook.
	waiting := guard.WithAdvisor(ctx, func(context.Context, string, []byte) (string, bool) {
		f.expect(t, 200, "POST", path+"/revoke", policyRevokeBody)
		return "", false
	})
	if block, _, _ := task.TargetGuard.Hooks().PreToolUse(waiting, "WebFetch", input); !block {
		t.Error("dispatched after revocation while waiting")
	}
	check(true)
	orig := browserLookupNetIP
	t.Cleanup(func() { browserLookupNetIP = orig })
	t.Setenv("ARTEX_LLM_BASE_URL", "")
	t.Setenv("LLM_BASE_URL", "")
	lookups := 0
	browserLookupNetIP = func(context.Context, string) ([]netip.Addr, error) {
		lookups++
		return nil, errors.New("unexpected browser lookup")
	}
	ic.SetResolver(browserFixtureResolver{})
	m := &Manager{tasks: map[string]*Task{task.ID: task}, interceptor: ic}
	if _, err := m.browserTaskPinDial(task.ID)(ctx, "tcp", "queue.example.test:443", dial); !errors.Is(err, db.ErrTaskPolicy) || lookups != 0 {
		t.Errorf("revoked browser: lookups=%d err=%v", lookups, err)
	}
}

func TestPolicyRevocationWorkerDispatch(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	v := createTestHTTPPolicy(t, f)
	path := policyPath(f.company, policySuffix(v.PolicyVersionID))
	f.expect(t, 200, "POST", path+"/approve", policyApproveBody)
	id := policyTask(t, f, f.company, v.PolicyVersionID)
	info := taskSandboxRunInfo(f.pg, t.TempDir(), strconv.FormatInt(id, 10))
	old := agent.CurrentSandboxExecutor()
	t.Cleanup(func() { agent.SetSandboxExecutor(old) })
	runner := &stubSandboxClient{}
	agent.SetSandboxExecutor(&agent.SandboxExecutor{Mode: sandbox.ModeRequired, Runner: runner})
	run := func() error {
		ctx := mcpWorkerContext(t, info)
		_, err := agent.ExecInSandbox(ctx, []string{"fixture"}, "", 1000, nil)
		return err
	}
	// The separate worker proxy has only a startup snapshot. It must not
	// receive grants whose revocation it cannot observe.
	rule, err := f.pg.Assets().CreateTaskInterceptRule(id, "allow", "exact_domain", "queue.example.test", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := run(); err == nil || len(runner.execs) != 0 {
		t.Error("exported a revocable grant to a static worker")
	}
	if _, err := ExportEgressGuardScope(f.pg, []int64{id}); err == nil {
		t.Error("exported a revocable grant to the offline overlay")
	}
	if ok, err := f.pg.Assets().DeleteTaskInterceptRule(id, rule.ID); err != nil || !ok {
		t.Fatal("remove fixture rule")
	}
	// Local-only work can still reach the final dispatch barrier. It has no
	// exported network allowlist, so test revocation during path preparation.
	info = agent.SandboxRunInfo{TaskID: info.TaskID, TaskDir: info.TaskDir, CheckDispatch: info.CheckDispatch}
	runner.execs = nil
	revoked := false
	info.PinPathGrants = func(context.Context) ([]sandbox.PathGrant, func(), error) {
		f.expect(t, 200, "POST", path+"/revoke", policyRevokeBody)
		revoked = true
		return nil, nil, nil
	}
	if err := run(); !revoked || !errors.Is(err, db.ErrTaskPolicy) || len(runner.execs) != 0 {
		t.Fatal("worker started after revocation while waiting for path grants")
	}
}

type policyResolver struct{ calls int }

func (r *policyResolver) Name() string { return "fixture" }
func (r *policyResolver) LookupIPs(context.Context, string) ([]netip.Addr, error) {
	r.calls++
	return nil, errors.New("unexpected lookup")
}

func TestPolicyRevocationPendingApproval(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	v := createTestHTTPPolicy(t, f)
	path := policyPath(f.company, policySuffix(v.PolicyVersionID))
	f.expect(t, 200, "POST", path+"/approve", policyApproveBody)
	id := policyTask(t, f, f.company, v.PolicyVersionID)
	f.exec(t, "UPDATE public.tasks SET target_gate=true WHERE id=$1", id)
	scope := db.TargetScopeRef{TaskID: id}
	pending := openTargetRow(t, f.pg, scope, "queued.example.test")
	ic := intercept.New(f.pg)
	resolver := &policyResolver{}
	ic.SetResolver(resolver)
	ic.SetDerivedExemptions(func() []string { return nil })
	f.expect(t, 200, "POST", path+"/revoke", policyRevokeBody)
	if err := ic.Decide(pending, true, "operator", ""); err == nil || resolver.calls != 0 {
		t.Fatalf("approval after revocation: lookups=%d err=%v", resolver.calls, err)
	}
	if row, err := f.pg.GetInterceptPending(pending); err != nil || row == nil || row.Status != "denied" || row.DecidedBy != "system" {
		t.Fatalf("stale request was not closed by the system: %+v, %v", row, err)
	}
	if pins, err := f.pg.ListTargetPins(scope); err != nil || len(pins) != 0 {
		t.Fatal("late approval created a pin")
	}
}

func TestPolicyRevocationRetestSource(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	v := saveReviewedPolicy(t, f, f.company, "Scope: queue.example.test")
	path := policyPath(f.company, policySuffix(v.PolicyVersionID))
	f.expect(t, 200, "POST", path+"/approve", policyApproveBody)
	taskID := policyTask(t, f, f.company, v.PolicyVersionID)
	fid, err := f.pg.AddFinding(taskID, 0, "test", "fixture", "low", "fixture", "", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, conv, created, err := f.pg.CreateFindingRetest(t.Context(), fid, "")
	if err != nil || !created {
		t.Fatalf("create local record: %v", err)
	}
	f.s.m.interceptor = intercept.New(f.pg)
	if _, _, err := f.s.m.interceptor.SetExemptions([]db.TargetExemption{{Host: "queue.example.test", Port: 443}}, "fixture"); err != nil {
		t.Fatal(err)
	}
	_, scope, err := f.s.m.browserRetestDialContext(t.Context(), conv.ID, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	ctx := intercept.WithTargetScope(t.Context(), scope)
	check := func(wantBlock bool) {
		t.Helper()
		if err := f.pg.CheckConversationPolicy(ctx, conv.ID); (err != nil) != wantBlock {
			t.Errorf("conversation: %v, want blocked=%t", err, wantBlock)
		}
		if err := intercept.LookupAllowed(ctx, "queue.example.test"); (err != nil) != wantBlock {
			t.Errorf("retest: %v, want blocked=%t", err, wantBlock)
		}
	}
	check(false)
	f.expect(t, 200, "POST", path+"/revoke", policyRevokeBody)
	check(true)
	f.exec(t, "DELETE FROM public.finding_retests WHERE conversation_id=$1", conv.ID)
	check(true)
}

func TestPolicyRevocationAdmissionQueue(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	v := createTestHTTPPolicy(t, f)
	path := policyPath(f.company, policySuffix(v.PolicyVersionID))
	f.expect(t, 200, "POST", path+"/approve", policyApproveBody)
	id := policyTask(t, f, f.company, v.PolicyVersionID)
	row, err := f.pg.GetTask(id)
	if err != nil {
		t.Fatal(err)
	}
	m := f.s.m
	m.interceptor = intercept.New(f.pg)
	task := m.taskFromPG(row)
	m.tasks = map[string]*Task{task.ID: task}
	s := newAdmissionTestServer(m, nil)
	if err := m.EnqueueTask(task.ID, "bootstrap"); err != nil {
		t.Fatal(err)
	}
	f.expect(t, 200, "POST", path+"/revoke", policyRevokeBody)
	s.reconcileConcurrency()
	got, err := f.pg.GetTask(id)
	live := task.lifecycleSnapshot()
	if err != nil || got == nil || got.Queued || !got.Paused || live.Queued || !live.Paused || s.engine.Started(task.ID) {
		t.Fatalf("expected paused task off the queue without a start; live=%+v, err=%v", live, err)
	}
	if err := m.ApplyTaskAdmission(task.ID, got.Status, got.Status, false, "resume", false, false, true); !errors.Is(err, db.ErrTaskPolicy) {
		t.Fatalf("readmitting a revoked task: %v", err)
	}
}
