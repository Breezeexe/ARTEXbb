package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/sandbox"
	actool "github.com/Autumn-27/norma/tool"
)

// TestEngineTaskSandboxRefreshesApprovedRootDomainMidRun reproduces #968:
// an intent/round starts with an unapproved root_domain row in task_scope, and
// the operator subsequently approves it without restarting the task. Bash
// (ExecInSandbox), WebFetch, sharedBrowserTool, and custom HTTP tools sharing
// the in-flight context must pick up the newly approved domain immediately (and
// drop it again if revoked).
func TestEngineTaskSandboxRefreshesApprovedRootDomainMidRun(t *testing.T) {
	prev := agent.CurrentSandboxExecutor()
	t.Cleanup(func() { agent.SetSandboxExecutor(prev) })

	stub := &stubSandboxClient{
		execResp: sandbox.ExecResponse{ExitCode: 0, Stdout: "ok"},
	}
	agent.SetSandboxExecutor(&agent.SandboxExecutor{
		Mode:   sandbox.ModeRequired,
		Runner: stub,
	})

	// The sandbox and the connection gate both consult the same live store.
	// A mock row in a second store would not cover mid-run revocation.
	pg := newPolicyHTTPFixture(t).pg
	task, err := pg.CreateTaskWithOptions("local scope fixture", "test approval refresh", db.TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Assets().AddAgentScope(task.ID, "root_domain", "fixture-app.test", "candidate", "agent"); err != nil {
		t.Fatal(err)
	}
	ic := intercept.New(pg)
	ic.SetDerivedExemptions(func() []string { return nil })
	e := NewEngine(&Manager{pg: pg, interceptor: ic})
	e.SetSandbox(stub, sandbox.ModeRequired, t.TempDir())

	// Freeze-avoidance test: ctx is created once when the intent/round begins.
	taskID := strconv.FormatInt(task.ID, 10)
	scope := intercept.TargetScope{TaskID: taskID, Interceptor: ic, PolicyCheck: ic.TaskPolicyCheck(taskID)}
	baseCtx := e.withTaskSandbox(intercept.WithTargetScope(t.Context(), scope), taskID)

	var receiverHits atomic.Int32
	var sub, lookalike string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receiverHits.Add(1)
		switch r.URL.Path {
		case "/redir-ok":
			http.Redirect(w, r, sub+"/probe", http.StatusFound)
			return
		case "/redir-evil":
			http.Redirect(w, r, lookalike+"/probe", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("FIXTURE_BODY"))
	}))
	t.Cleanup(target.Close)
	fixture := newHTTPPolicyFixture(t)
	apex := fixture.addHost(target, "fixture-app.test")
	sub = fixture.addHost(target, "sub.fixture-app.test")
	lookalike = fixture.addHost(target, "evil-fixture-app.test")
	recorder := startBrowserTestRecorder(t)
	fixture.recorder(recorder)
	ctx := fixture.context(baseCtx)

	wf := agent.NewWebFetchTool(ctx, recorder.ProxyAddr(), recorder.CACertPath())
	browserCalls := 0
	browser := &sharedBrowserTool{
		CoreTool: actool.Build(actool.Spec{
			Name:        "browser_navigate",
			Description: "navigate",
			Run: func(_ context.Context, _ json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
				browserCalls++
				return actool.Text("NAVIGATED"), nil
			},
		}),
	}
	httpSpec, _ := json.Marshal(map[string]any{
		"method": "GET",
		"url":    apex + "/probe",
	})
	wfInput, _ := json.Marshal(map[string]any{"url": apex + "/probe"})
	wfSubInput, _ := json.Marshal(map[string]any{"url": sub + "/probe"})
	wfRedirOKInput, _ := json.Marshal(map[string]any{"url": apex + "/redir-ok"})
	wfRedirEvilInput, _ := json.Marshal(map[string]any{"url": apex + "/redir-evil"})
	wfLookalikeInput, _ := json.Marshal(map[string]any{"url": lookalike + "/probe"})
	browserInput, _ := json.Marshal(map[string]any{"url": "https://fixture-app.test/app"})

	// 1. Before operator approval: fixture-app.test must NOT be in ScopeDomains and all tools must deny it.
	if _, err := agent.ExecInSandbox(ctx, []string{"curl", "https://fixture-app.test"}, "", 5000, nil); err != nil {
		t.Fatalf("ExecInSandbox before approval: %v", err)
	}
	if len(stub.execs) != 1 || len(stub.execs[0].ScopeDomains) != 0 {
		t.Fatalf("expected empty ScopeDomains before approval, got %+v", stub.execs[0].ScopeDomains)
	}
	if res, err := wf.Call(ctx, wfInput, &actool.ToolContext{}); err != nil || !res.IsError || !strings.Contains(res.Flatten(), "not in task scope") {
		t.Fatalf("WebFetch before approval: res=%+v err=%v", res, err)
	}
	if res, err := browser.Call(ctx, browserInput, &actool.ToolContext{}); err != nil || !res.IsError || !strings.Contains(res.Flatten(), "not in task scope") {
		t.Fatalf("sharedBrowser before approval: res=%+v err=%v", res, err)
	}
	if res, err := (&Server{}).runHTTPTool(ctx, "probe", httpSpec, map[string]any{}, nil); err != nil || !res.IsError || !strings.Contains(res.Flatten(), "not in task scope") {
		t.Fatalf("runHTTPTool before approval: res=%+v err=%v", res, err)
	}
	if receiverHits.Load() != 0 || browserCalls != 0 {
		t.Fatalf("unapproved domain leaked outbound traffic: receiverHits=%d browserCalls=%d", receiverHits.Load(), browserCalls)
	}

	// 2. Operator approves root_domain fixture-app.test while the same intent/round ctx is active.
	_, err = pg.Assets().AddOperatorScope(task.ID, "root_domain", "fixture-app.test", "fixture")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := agent.ExecInSandbox(ctx, []string{"curl", "https://fixture-app.test"}, "", 5000, nil); err != nil {
		t.Fatalf("ExecInSandbox after approval: %v", err)
	}
	if len(stub.execs) != 2 || len(stub.execs[1].ScopeDomains) != 1 || stub.execs[1].ScopeDomains[0] != "fixture-app.test" {
		t.Fatalf("ExecInSandbox did not pick up newly approved root_domain fixture-app.test: got %+v", stub.execs[1].ScopeDomains)
	}

	for name, payload := range map[string]json.RawMessage{
		"apex":      wfInput,
		"subdomain": wfSubInput,
		"redirect":  wfRedirOKInput,
	} {
		res, err := wf.Call(ctx, payload, &actool.ToolContext{})
		if err != nil || res.IsError || !strings.Contains(res.Flatten(), "FIXTURE_BODY") {
			t.Fatalf("WebFetch (%s) after approval failed on same session tool: isErr=%v text=%q err=%v", name, res.IsError, res.Flatten(), err)
		}
	}
	if res, err := wf.Call(ctx, wfRedirEvilInput, &actool.ToolContext{}); err != nil || !res.IsError || !strings.Contains(res.Flatten(), "sandbox WebFetch blocked redirect") {
		t.Fatalf("WebFetch out-of-scope redirect should remain blocked, got isErr=%v text=%q err=%v", res.IsError, res.Flatten(), err)
	}
	if res, err := wf.Call(ctx, wfLookalikeInput, &actool.ToolContext{}); err != nil || !res.IsError || !strings.Contains(res.Flatten(), "not in task scope") {
		t.Fatalf("WebFetch lookalike domain should remain blocked, got isErr=%v text=%q err=%v", res.IsError, res.Flatten(), err)
	}

	if res, err := browser.Call(ctx, browserInput, &actool.ToolContext{}); err != nil || res.IsError || res.Flatten() != "NAVIGATED" {
		t.Fatalf("sharedBrowser after approval failed: isErr=%v text=%q err=%v", res.IsError, res.Flatten(), err)
	}

	if res, err := (&Server{}).runHTTPTool(ctx, "probe", httpSpec, map[string]any{}, nil); err != nil || res.IsError || !strings.Contains(res.Flatten(), "FIXTURE_BODY") {
		t.Fatalf("runHTTPTool after approval failed: isErr=%v text=%q err=%v", res.IsError, res.Flatten(), err)
	}

	// 3. Operator revokes fixture-app.test while the same intent/round ctx is active: must fail closed again.
	before := receiverHits.Load()
	grants, err := pg.Assets().ListTaskScope(task.ID)
	if err != nil || len(grants) != 1 || !grants[0].ApprovedByOperator || grants[0].Domain != "fixture-app.test" {
		t.Fatalf("unexpected fixture approval: %+v, %v", grants, err)
	}
	if ok, err := pg.Assets().DeleteTaskScope(task.ID, grants[0].ID); err != nil || !ok {
		t.Fatalf("revoke fixture approval: ok=%v err=%v", ok, err)
	}

	if _, err := agent.ExecInSandbox(ctx, []string{"curl", "https://fixture-app.test"}, "", 5000, nil); err != nil {
		t.Fatalf("ExecInSandbox after revocation: %v", err)
	}
	if len(stub.execs) != 3 || len(stub.execs[2].ScopeDomains) != 0 {
		t.Fatalf("ExecInSandbox retained revoked domain: %+v", stub.execs[2].ScopeDomains)
	}
	if res, err := wf.Call(ctx, wfInput, &actool.ToolContext{}); err != nil || !res.IsError || !strings.Contains(res.Flatten(), "not in task scope") {
		t.Fatalf("WebFetch retained revoked domain: res=%+v err=%v", res, err)
	}
	if res, err := browser.Call(ctx, browserInput, &actool.ToolContext{}); err != nil || !res.IsError || !strings.Contains(res.Flatten(), "not in task scope") {
		t.Fatalf("sharedBrowser retained revoked domain: res=%+v err=%v", res, err)
	}
	if res, err := (&Server{}).runHTTPTool(ctx, "probe", httpSpec, map[string]any{}, nil); err != nil || !res.IsError || !strings.Contains(res.Flatten(), "not in task scope") {
		t.Fatalf("runHTTPTool retained revoked domain: res=%+v err=%v", res, err)
	}
	if receiverHits.Load() != before || browserCalls != 1 {
		t.Fatalf("traffic after revocation: receiver=%d (was %d) browser=%d", receiverHits.Load(), before, browserCalls)
	}
}
