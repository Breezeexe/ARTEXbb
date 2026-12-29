package agent

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/guard"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
)

// Step 1.9: the WebFetch tool of every agent kind checks each redirect hop
// against the target gate and enforces the public-destination boundary even
// when interactive approvals are disabled.
// Step 2.1: in a gated scope WebFetch has no direct retry.

// passHooks lets every tool call run.
type passHooks struct{}

func (passHooks) PreToolUse(context.Context, string, []byte) (bool, string, []byte) {
	return false, "", nil
}

func (passHooks) PostToolUse(context.Context, string, []byte, []byte, bool) {}

func (passHooks) Stop(context.Context, []llm.Message) (bool, []string, string) {
	return false, nil, ""
}

// redirectPair is a server that redirects to a second one on another port of
// 127.0.0.1, so the hop is another target (an IP literal: never resolved).
type redirectPair struct {
	start, final         string // URLs
	startHits, finalHits *atomic.Int64
	finalKey             string // host:port of the redirect target
}

const (
	webFetchPublicIP    = "8.8.8.8"
	webFetchAlternateIP = "1.1.1.1"
)

func newRedirectPair(t *testing.T) redirectPair {
	t.Helper()
	return routedRedirectPair(t, nil, "")
}

// A public identity is test input only. Openers map exact checked literals to
// these local listeners; nothing is sent to the public addresses.
func routedHTTPURL(t *testing.T, server *httptest.Server, ip string, dialer *testDialer) string {
	t.Helper()
	local := server.Listener.Addr().String()
	_, port, err := net.SplitHostPort(local)
	if err != nil {
		t.Fatal(err)
	}
	publicAddr := net.JoinHostPort(ip, port)
	dialer.route(publicAddr, local)
	return "http://" + publicAddr
}

func routedRedirectPair(t *testing.T, dialer *testDialer, finalIP string) redirectPair {
	t.Helper()
	p := redirectPair{startHits: &atomic.Int64{}, finalHits: &atomic.Int64{}}
	final := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.finalHits.Add(1)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("redirect-target-reached"))
	}))
	t.Cleanup(final.Close)
	finalURL := final.URL
	if finalIP != "" {
		finalURL = routedHTTPURL(t, final, finalIP, dialer)
	}
	start := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.startHits.Add(1)
		http.Redirect(w, r, finalURL+"/final?token=redirect-query-secret", http.StatusFound)
	}))
	t.Cleanup(start.Close)
	startURL := start.URL
	if dialer != nil {
		startURL = routedHTTPURL(t, start, webFetchPublicIP, dialer)
	}
	u, _ := url.Parse(finalURL)
	p.start, p.final, p.finalKey = startURL+"/start", finalURL+"/final", u.Host
	return p
}

// gatedScope is a gated target scope on task taskID, whose rows are removed
// afterwards.
func gatedScope(t *testing.T, d *db.DB, taskID string) intercept.TargetScope {
	t.Helper()
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM intercept_pending WHERE task_id=$1`, taskID) })
	ic := intercept.New(d)
	ic.SetDerivedExemptions(func() []string { return nil })
	return intercept.TargetScope{TaskID: taskID, Enabled: func() bool { return true },
		WaitBound: intercept.DefaultTargetWaitBound, Interceptor: ic}
}

// openRedirectRequests returns the target keys of the open requests of task.
func openRedirectRequests(t *testing.T, d *db.DB, taskID string) []string {
	t.Helper()
	rows, err := d.Query(`SELECT target_key FROM intercept_pending WHERE task_id=$1 AND status='pending' AND target_key IS NOT NULL ORDER BY id`, taskID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k)
	}
	return keys
}

func fetchInputJSON(u string) string {
	b, _ := json.Marshal(map[string]string{"url": u})
	return string(b)
}

// Each agent kind that carries WebFetch runs a scripted WebFetch on a URL that
// redirects to a target no pin covers. The hooks let the call run, so the hop
// is what the gate sees: each kind must stop at the hop, leave the redirect
// target untouched and open one request for it. Orchestration-only agents
// (auto, mainagent) carry no WebFetch at all. The origin is pinned first: the
// hooks never check it here, and the pinned dialer (step 2.1) connects only to
// a pinned target.
func TestWebFetchRedirectCheckWiredOnEveryAgentKind(t *testing.T) {
	for _, kind := range []string{"worker", "planner", "pentest", "chat"} {
		t.Run(kind, func(t *testing.T) {
			f := newHookReachFixture(t)
			d := testDB(t)
			t.Cleanup(func() { _ = d.Close() })
			scope, _, dialer := dialFixture(t, d, f.taskID)
			pair := routedRedirectPair(t, dialer, webFetchAlternateIP)
			pinTarget(t, d, scope, pair.start)
			ctx := intercept.WithTargetScope(t.Context(), scope)
			prov := toolCallThenStop("WebFetch", fetchInputJSON(pair.start))

			switch kind {
			case "worker":
				payload := map[string]any{"summary": "redirect probe"}
				intentID, err := f.ts.AddNode("intent", payload, 0, "running", "planner", nil)
				if err != nil {
					t.Fatal(err)
				}
				raw, _ := json.Marshal(payload)
				w := NewWorker(prov, "test-model", f.workDir, nil, 0, 3)
				if _, _, err := w.Execute(ctx, "work#1", f.expID, nil, f.ts, &db.Node{ID: intentID, Payload: raw}, passHooks{}, nil, nil, nil); err != nil {
					t.Fatal(err)
				}
			case "planner":
				p := NewPlanner(prov, "test-model", f.workDir, nil, 0, 3)
				if _, _, err := p.Plan(ctx, f.expID, nil, f.ts, "probe goal", nil, passHooks{}, nil); err != nil {
					t.Fatal(err)
				}
			case "pentest":
				c := NewChatAgent(prov, "test-model", t.TempDir(), nil, 0)
				c.SetGuard(guard.New())
				if _, err := c.Chat(ctx, "pentest", "conv-redirect-pentest", "fetch it", 3, 0, false, nil); err != nil {
					t.Fatal(err)
				}
			case "chat":
				c := NewChatAgent(prov, "test-model", t.TempDir(), nil, 0)
				c.SetGuard(guard.New())
				if _, err := c.Chat(ctx, "assistant", "conv-redirect-probe", "fetch it", 3, 0, false, nil); err != nil {
					t.Fatal(err)
				}
			}

			if pair.startHits.Load() != 1 {
				t.Fatalf("the fetch did not run: %d hits on the origin", pair.startHits.Load())
			}
			if pair.finalHits.Load() != 0 {
				t.Fatal("the redirect was followed to a target no pin covers")
			}
			if keys := openRedirectRequests(t, d, f.taskID); len(keys) != 1 || keys[0] != pair.finalKey {
				t.Fatalf("open requests = %v, want one for %s", keys, pair.finalKey)
			}
		})
	}
}

// A failed recording connection must not allow a direct retry, even if a run
// was built while interactive approvals were off and they are enabled later.
func TestWebFetchNoDirectRetryAfterLiveApprovalSwitch(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	f := newHookReachFixture(t)
	scope, _, dialer := dialFixture(t, d, f.taskID)
	var on atomic.Bool
	scope.Enabled = on.Load
	pair := routedRedirectPair(t, dialer, webFetchAlternateIP)
	proxy := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	}))
	t.Cleanup(proxy.Close)
	pins := registerRecordingProxy(t, proxy.URL)

	ctx := intercept.WithTargetScope(t.Context(), scope)
	tool := NewWebFetchTool(ctx, proxy.URL, "")
	on.Store(true)
	pinTarget(t, d, scope, pair.start)
	res, err := tool.Call(ctx, []byte(fetchInputJSON(pair.start)), &actool.ToolContext{})
	if err != nil || !res.IsError || pins() == 0 {
		t.Fatalf("want failure through the recorder, got err=%v result=%q pins=%d", err, res.Flatten(), pins())
	}
	if len(dialer.calls()) != 0 || pair.startHits.Load() != 0 || pair.finalHits.Load() != 0 {
		t.Fatalf("direct retry opened %v, hits origin=%d target=%d", dialer.calls(), pair.startHits.Load(), pair.finalHits.Load())
	}
}

func webFetchScopeWithoutApprovals(ctx context.Context, dialer *testDialer) context.Context {
	ic := intercept.New(nil)
	ic.SetDerivedExemptions(func() []string { return nil })
	ic.SetBaseDialer(dialer.dial)
	return intercept.WithTargetScope(ctx, intercept.TargetScope{
		TaskID: "7", Enabled: func() bool { return false }, Interceptor: ic,
	})
}

func TestWebFetchWithPromptsOffAllowsApprovedRedirectsAndEnforcesLimit(t *testing.T) {
	pinNoiseOff(t)
	dialer := newTestDialer()
	ctx := approvedFixtureScope(t, t.Context(), dialer, webFetchPublicIP, webFetchAlternateIP)
	pair := routedRedirectPair(t, dialer, webFetchAlternateIP)
	if out, isErr := callWebFetch(t, ctx, "", pair.start); isErr || !strings.Contains(out, "redirect-target-reached") {
		t.Fatalf("public redirect failed: error=%v out=%q", isErr, out)
	}
	if pair.startHits.Load() != 1 || pair.finalHits.Load() != 1 {
		t.Fatalf("hits origin=%d target=%d, want one each", pair.startHits.Load(), pair.finalHits.Load())
	}

	loop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, r.URL.Path+"x", http.StatusFound)
	}))
	t.Cleanup(loop.Close)
	loopURL := routedHTTPURL(t, loop, webFetchPublicIP, dialer)
	got, isErr := callWebFetch(t, ctx, "", loopURL+"/l")
	if !isErr || !strings.Contains(got, "stopped after 10 redirects") {
		t.Fatalf("redirect loop: error=%v result=%q", isErr, got)
	}
}

func TestWebFetchWithPromptsOffDeniesInternalDestinationAndRedirect(t *testing.T) {
	pinNoiseOff(t)
	dialer := newTestDialer()
	ctx := approvedFixtureScope(t, t.Context(), dialer, webFetchPublicIP)
	pair := routedRedirectPair(t, dialer, "")
	secretURL := pair.final + "?token=direct-query-secret"
	for name, callCtx := range map[string]context.Context{"prompts disabled": ctx, "no scope": t.Context()} {
		if out, isErr := callWebFetch(t, callCtx, "", secretURL); !isErr ||
			!strings.Contains(out, intercept.TargetNonPublic) || strings.Contains(out, "direct-query-secret") {
			t.Fatalf("%s: want private-destination refusal without URL secret, got error=%v out=%q", name, isErr, out)
		}
	}
	out, isErr := callWebFetch(t, ctx, "", pair.start)
	if !isErr || !strings.Contains(out, intercept.TargetNonPublic) || strings.Contains(out, "redirect-query-secret") {
		t.Fatalf("want redirect refusal without URL secret, got error=%v out=%q", isErr, out)
	}
	if dials := dialer.calls(); len(dials) != 1 || pair.startHits.Load() != 1 || pair.finalHits.Load() != 0 {
		t.Fatalf("want only origin reached: dials=%v hits origin=%d target=%d", dials, pair.startHits.Load(), pair.finalHits.Load())
	}
}

func TestWebFetchWithPromptsOffRefusesUnapprovedRedirect(t *testing.T) {
	pinNoiseOff(t)
	dialer := newTestDialer()
	ctx := approvedFixtureScope(t, t.Context(), dialer, webFetchPublicIP)
	pair := routedRedirectPair(t, dialer, webFetchAlternateIP)
	body, failed := callWebFetch(t, ctx, "", pair.start)
	if !failed || !strings.Contains(body, "TARGET_NOT_APPROVED") || strings.Contains(body, "redirect-query-secret") {
		t.Fatalf("unapproved redirect: failed=%v body=%q", failed, body)
	}
	if calls := dialer.calls(); len(calls) != 1 || pair.startHits.Load() != 1 || pair.finalHits.Load() != 0 {
		t.Fatalf("unapproved redirect: calls=%v origin=%d target=%d", calls, pair.startHits.Load(), pair.finalHits.Load())
	}
}

// pinTarget opens the request for the target of rawURL in scope and approves
// it, as a click on the approval card does.
func pinTarget(t *testing.T, d *db.DB, scope intercept.TargetScope, rawURL string) {
	t.Helper()
	ic, input := scope.Interceptor, []byte(fetchInputJSON(rawURL))
	reqs, res := ic.CheckTargets(t.Context(), scope, "WebFetch", input)
	if res.Code != "" || len(reqs) != 1 {
		t.Fatalf("%s: requests=%+v result=%+v, want one request", rawURL, reqs, res)
	}
	scope.WaitBound = 0
	if res = ic.RequestTargets(t.Context(), scope, "WebFetch", input, reqs, nil); res.Code != intercept.TargetApprovalPending || res.PendingID == 0 {
		t.Fatalf("%s: request = %+v", rawURL, res)
	}
	if err := ic.Decide(res.PendingID, true, "test", "192.0.2.1"); err != nil {
		t.Fatal(err)
	}
	taskID, err := strconv.ParseInt(scope.TaskID, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM target_pins WHERE task_id=$1`, taskID) })
}

// callWebFetch runs the WebFetch tool the agents build, with proxy.
func callWebFetch(t *testing.T, ctx context.Context, proxy, u string) (string, bool) {
	t.Helper()
	tools := withWebFetch(ctx, nil, proxy, "")
	if len(tools) != 1 || tools[0].Name() != "WebFetch" {
		t.Fatalf("withWebFetch built %d tools", len(tools))
	}
	res, err := tools[0].Call(ctx, json.RawMessage(fetchInputJSON(u)), &actool.ToolContext{})
	if err != nil {
		t.Fatal(err)
	}
	return res.Flatten(), res.IsError
}
