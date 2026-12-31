package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/sandbox"
	"github.com/Autumn-27/norma/llm"
	"iter"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/intercept"
)

func programTaskFixture(t *testing.T) *policyHTTPFixture {
	t.Helper()
	f := newPolicyHTTPFixture(t)
	f.s.m.tasks = map[string]*Task{}
	f.s.m.dir = t.TempDir()
	f.s.m.assets = f.pg.Assets()
	f.s.m.interceptor = intercept.New(f.pg)
	f.s.engine = NewEngine(f.s.m)
	f.s.ctx = t.Context()
	return f
}

func TestCreateProgramTaskPrepared(t *testing.T) {
	f := programTaskFixture(t)
	v := saveReviewedPolicy(t, f, f.company, "Scope: example.com\nScope: *.example.com\nScope: 8.8.8.0/24\nExcluded: blocked.example.com\nProhibited: denial of service")
	approveReportRules(t, f, f.company, v.PolicyVersionID)
	body := fmt.Sprintf(`{"description":"local fixture","goal":"[targetless] Prepare a local task and inspect its approved program scope without starting any research or report submission.","company_id":%d,"policy_version_id":%d}`, f.company, v.PolicyVersionID)
	w := f.request("POST", "/api/tasks", f.token, body, nil)
	if w.Code != 201 {
		t.Fatalf("create status=%d body=%s", w.Code, w.Body.String())
	}
	var task struct {
		ID              string `json:"id"`
		CompanyID       int64  `json:"company_id"`
		PolicyVersionID int64  `json:"policy_version_id"`
		Paused          bool   `json:"paused"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &task); err != nil {
		t.Fatal(err)
	}
	if task.CompanyID != f.company || task.PolicyVersionID != v.PolicyVersionID || !task.Paused {
		t.Fatalf("binding/prepared=%+v", task)
	}
	w = f.expect(t, 200, "GET", "/api/tasks/"+task.ID+"/program-policy", "")
	var policy db.TaskProgramPolicy
	if err := json.Unmarshal(w.Body.Bytes(), &policy); err != nil {
		t.Fatal(err)
	}
	if !policy.Current || len(policy.Scope) != 3 || !strings.Contains(policy.SourceDocument, "denial of service") {
		t.Fatalf("policy scope/source=%+v", policy)
	}
	id, _ := strconv.ParseInt(task.ID, 10, 64)
	row, err := f.pg.GetTask(id)
	if err != nil {
		t.Fatal(err)
	}
	reopened := f.s.m.taskFromPG(row)
	if reopened.PolicyVersionID == nil || *reopened.PolicyVersionID != v.PolicyVersionID || !reopened.Paused || f.s.engine.Started(task.ID) {
		t.Fatal("reopen lost binding or launched prepared task")
	}
	for _, kind := range []string{"goal", "intent"} {
		nodes, err := reopened.Store.ListByKind(kind, 10)
		if err != nil || len(nodes) != 0 {
			t.Fatalf("preparation created %s: %v", kind, err)
		}
	}
	f.expect(t, 200, "GET", "/api/tasks/"+task.ID, "")
	f.expect(t, 200, "GET", fmt.Sprintf("/api/tasks?company=%d", f.company), "")
	f.expect(t, 200, "GET", "/api/tasks/"+task.ID+"/scope", "")
	f.expect(t, 409, "PATCH", "/api/tasks/"+task.ID, `{"target_gate":false}`)
	info, err := taskSandboxRunInfoChecked(f.pg, t.TempDir(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	pol, err := sandbox.NewEgressPolicy(task.ID, info.ScopeDomains, info.ScopeCIDRs, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = pol.SetDeny(info.DenyRules); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		host    string
		allowed bool
	}{{"example.com", true}, {"a.example.com", true}, {"other-example.com", false}, {"blocked.example.com", false}, {"8.8.8.8", true}, {"8.8.9.8", false}, {"127.0.0.1", false}, {"169.254.169.254", false}, {"10.0.0.1", false}} {
		if pol.HostInScope(tc.host) != tc.allowed {
			t.Errorf("preflight %s allowed=%t", tc.host, tc.allowed)
		}
	}

}

const programGoal = "[targetless] Prepare local evidence and verify the approved rules without performing network research or submitting any report."

func createProgramTask(t *testing.T, f *policyHTTPFixture, version int64) *Task {
	t.Helper()
	body := fmt.Sprintf(`{"description":"fixture","goal":%q,"company_id":%d,"policy_version_id":%d}`, programGoal, f.company, version)
	w := f.expect(t, 201, "POST", "/api/tasks", body)
	var dto TaskDTO
	if err := json.Unmarshal(w.Body.Bytes(), &dto); err != nil {
		t.Fatal(err)
	}
	task, ok := f.s.m.Task(dto.ID)
	if !ok {
		t.Fatal("missing prepared task")
	}
	return task
}

type programScopeResolver struct {
	calls int
	ips   []netip.Addr
}

func (r *programScopeResolver) Name() string { return "program-fixture" }
func (r *programScopeResolver) LookupIPs(context.Context, string) ([]netip.Addr, error) {
	r.calls++
	return r.ips, nil
}

func TestProgramTaskLiveTargetScope(t *testing.T) {
	f := programTaskFixture(t)
	v := saveReviewedPolicy(t, f, f.company, "Scope: example.com\nScope: *.example.org\nScope: 8.8.8.0/24\nExcluded: blocked.example.org\nExcluded: 8.8.8.64/26\nProhibited: denial of service")
	approveReportRules(t, f, f.company, v.PolicyVersionID)
	task := createProgramTask(t, f, v.PolicyVersionID)
	id, _ := strconv.ParseInt(task.ID, 10, 64)
	resolver := &programScopeResolver{ips: []netip.Addr{netip.MustParseAddr("93.184.216.34")}}
	ic := f.s.m.interceptor
	ic.SetResolver(resolver)
	ic.SetDerivedExemptions(func() []string { return nil })
	scope := task.targetScope(0)
	ctx := intercept.WithTargetScope(t.Context(), scope)
	for _, tc := range []struct {
		host    string
		allowed bool
	}{{"example.com", true}, {"a.example.com", false}, {"a.example.org", true}, {"example.org", false}, {"blocked.example.org", false}, {"neighbor.org", false}, {"8.8.8.1", true}, {"8.8.8.65", false}, {"8.8.8.0/27", true}, {"8.8.8.0/24", false}, {"8.8.9.0/24", false}, {"127.0.0.1", false}, {"::ffff:127.0.0.1", false}} {
		err := f.pg.CheckTaskProgramTarget(ctx, id, tc.host, nil)
		if (err == nil) != tc.allowed {
			t.Errorf("live evaluator %s=%v want allowed=%t", tc.host, err, tc.allowed)
		}
	}
	for _, tc := range []struct {
		url     string
		allowed bool
	}{{"https://example.com", true}, {"https://a.example.org", true}, {"https://blocked.example.org", false}, {"https://neighbor.org", false}} {
		before := resolver.calls
		requests, result := ic.CheckTargets(ctx, scope, "WebFetch", []byte(fmt.Sprintf(`{"url":%q}`, tc.url)))
		if (result.Code == "" && len(requests) == 0) != tc.allowed {
			t.Errorf("tool target %s: requests=%v result=%+v", tc.url, requests, result)
		}
		if !tc.allowed && resolver.calls != before {
			t.Error("out-of-scope name reached resolver")
		}
	}
	for _, tc := range []struct {
		command string
		allowed bool
	}{{"nmap 8.8.8.0/27", true}, {"nmap 8.8.8.0/24", false}} {
		requests, result := ic.CheckTargets(ctx, scope, "Bash", []byte(fmt.Sprintf(`{"command":%q}`, tc.command)))
		if (result.Code == "" && len(requests) == 0) != tc.allowed {
			t.Errorf("range tool %s: requests=%v result=%+v", tc.command, requests, result)
		}
	}
	if err := f.pg.CheckTaskProgramTarget(ctx, id, "example.com", []netip.Addr{netip.MustParseAddr("8.8.8.65")}); err == nil {
		t.Error("excluded DNS address accepted")
	}
	// A retained manual pin and an explicit exemption cannot widen the program.
	f.exec(t, `INSERT INTO target_pins(task_id,host,pinned_ips) VALUES ($1,'neighbor.org','{93.184.216.34}')`, id)
	if _, _, err := ic.SetExemptions([]db.TargetExemption{{Host: "neighbor.org", Port: 443}}, "fixture"); err != nil {
		t.Fatal(err)
	}
	opened := 0
	dial := intercept.PinnedDialerVia("WebFetch", true, func(context.Context, string, string) (net.Conn, error) {
		opened++
		return nil, errors.New("fixture open")
	})
	if _, err := dial(ctx, "tcp", "neighbor.org:443"); err == nil || opened != 0 {
		t.Fatal("legacy pin bypassed program upper bound")
	}
	fid, err := f.pg.AddFinding(id, 0, "test", "local fixture", "low", "fixture", "", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, conv, _, err := f.pg.CreateFindingRetest(ctx, fid, "")
	if err != nil {
		t.Fatal(err)
	}
	_, retest, err := f.s.m.browserRetestDialContext(ctx, conv.ID, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if err = f.pg.CheckConversationProgramTarget(ctx, conv.ID, "example.com", nil); err != nil {
		t.Fatal(err)
	}
	if err = f.pg.CheckConversationProgramTarget(ctx, conv.ID, "neighbor.org", nil); err == nil {
		t.Fatal("retest widened its source scope")
	}
	retestCtx := intercept.WithTargetScope(ctx, retest)
	if _, err = dial(retestCtx, "tcp", "neighbor.org:443"); err == nil || opened != 0 {
		t.Fatal("retest reached out-of-scope socket")
	}
	pending := openTargetRow(t, f.pg, db.TargetScopeRef{TaskID: id}, "outside.example.net")
	beforeLookup := resolver.calls
	if err := ic.Decide(pending, true, "operator", ""); err == nil || resolver.calls != beforeLookup {
		t.Error("out-of-scope pending approval resolved or pinned a target")
	}
	// The prepared run and all retained contexts continue to name the same revision.
	f.expect(t, 200, "POST", policyPath(f.company, policySuffix(v.PolicyVersionID))+"/revoke", policyRevokeBody)
	if err = f.pg.CheckTaskProgramTarget(ctx, id, "example.com", nil); err == nil {
		t.Fatal("revoked approval accepted")
	}
	if _, err = dial(ctx, "tcp", "example.com:443"); err == nil || opened != 0 {
		t.Fatal("revoked context opened socket")
	}
	p, err := f.pg.TaskProgramPolicy(ctx, id)
	if err != nil || p.Current {
		t.Fatalf("historical policy=%+v %v", p, err)
	}
	info, err := taskSandboxRunInfoChecked(f.pg, t.TempDir(), task.ID)
	if err == nil || len(info.ScopeDomains)+len(info.ScopeCIDRs) != 0 {
		t.Fatal("revocation exported snapshot grants")
	}
}

func TestProgramTaskRejectsInvalidPolicyBindings(t *testing.T) {
	f := programTaskFixture(t)
	current := saveReviewedPolicy(t, f, f.company, "Scope: example.com")
	approveReportRules(t, f, f.company, current.PolicyVersionID)
	draft := saveReviewedPolicy(t, f, f.company, "Scope: draft.example.com")
	foreign := saveReviewedPolicy(t, f, f.other, "Scope: foreign.example.com")
	approveReportRules(t, f, f.other, foreign.PolicyVersionID)
	for _, tc := range []struct {
		name  string
		patch map[string]any
	}{
		{"draft", map[string]any{"policy_version_id": draft.PolicyVersionID}},
		{"foreign", map[string]any{"policy_version_id": foreign.PolicyVersionID}},
		{"missing revision", map[string]any{"policy_version_id": nil}},
		{"missing owner", map[string]any{"company_id": nil}},
		{"zero owner", map[string]any{"company_id": 0}},
		{"legacy attribution", map[string]any{"company_ids": []int64{f.company}}},
		{"gate opt out", map[string]any{"target_gate": false}},
		{"lab mode", map[string]any{"task_mode": "ctf"}},
		{"normalized lab mode", map[string]any{"task_mode": " CTF "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := map[string]any{"description": "fixture", "goal": programGoal, "company_id": f.company, "policy_version_id": current.PolicyVersionID}
			for k, v := range tc.patch {
				body[k] = v
			}
			raw, _ := json.Marshal(body)
			w := f.request("POST", "/api/tasks", f.token, string(raw), nil)
			if w.Code != 400 {
				t.Fatalf("invalid binding status=%d body=%s", w.Code, w.Body.String())
			}
		})
	}
	create := func(version int64) {
		t.Helper()
		body := fmt.Sprintf(`{"description":"fixture","goal":%q,"company_id":%d,"policy_version_id":%d}`, programGoal, f.company, version)
		if w := f.request("POST", "/api/tasks", f.token, body, nil); w.Code != 400 {
			t.Fatalf("inactive/non-executable revision created status=%d", w.Code)
		}
	}
	f.expect(t, 200, "POST", policyPath(f.company, policySuffix(current.PolicyVersionID))+"/revoke", policyRevokeBody)
	create(current.PolicyVersionID)
	approveReportRules(t, f, f.company, draft.PolicyVersionID)
	create(current.PolicyVersionID)
	opaque := saveReviewedPolicy(t, f, f.company, "Scope: a reference to example.com in prose")
	approveReportRules(t, f, f.company, opaque.PolicyVersionID)
	create(opaque.PolicyVersionID)
	private := saveReviewedPolicy(t, f, f.company, "Scope: 127.0.0.1")
	approveReportRules(t, f, f.company, private.PolicyVersionID)
	create(private.PolicyVersionID)
	if tasks, err := f.pg.ListTasks(); err != nil || len(tasks) != 0 {
		t.Fatalf("invalid bindings saved tasks=%d err=%v", len(tasks), err)
	}
}

func TestPreparedProgramTaskRestartAndSupersession(t *testing.T) {
	f := programTaskFixture(t)
	v := saveReviewedPolicy(t, f, f.company, "Scope: example.com")
	approveReportRules(t, f, f.company, v.PolicyVersionID)
	task := createProgramTask(t, f, v.PolicyVersionID)
	m := &Manager{pg: f.pg, assets: f.pg.Assets(), dir: t.TempDir(), tasks: map[string]*Task{}, interceptor: intercept.New(f.pg)}
	s := newAdmissionTestServer(m, func(*Task) bool { return false })
	s.restoreTaskRuntimes()
	reopened, ok := m.Task(task.ID)
	if !ok || !reopened.Paused || reopened.PolicyVersionID == nil || *reopened.PolicyVersionID != v.PolicyVersionID || s.engine.Started(task.ID) {
		t.Fatal("restart auto-ran or rebound prepared task")
	}
	next := saveReviewedPolicy(t, f, f.company, "Scope: replacement.example.com")
	approveReportRules(t, f, f.company, next.PolicyVersionID)
	id, _ := strconv.ParseInt(task.ID, 10, 64)
	if err := f.pg.CheckTaskProgramTarget(t.Context(), id, "example.com", nil); err == nil {
		t.Fatal("old approval survived replacement")
	}
	if err := f.pg.CheckTaskProgramTarget(t.Context(), id, "replacement.example.com", nil); err == nil {
		t.Fatal("task silently adopted replacement scope")
	}
	row, err := f.pg.GetTask(id)
	if err != nil || row.PolicyVersionID == nil || *row.PolicyVersionID != v.PolicyVersionID {
		t.Fatal("immutable binding changed")
	}
	f.exec(t, `ALTER FUNCTION public.current_program_policy(bigint) RENAME TO offline`)
	info, err := taskSandboxRunInfoChecked(f.pg, t.TempDir(), task.ID)
	if err == nil || len(info.ScopeDomains)+len(info.ScopeCIDRs) != 0 {
		t.Fatal("unavailable live reader reused grants")
	}
}

// Stop at the public provider boundary: capture assembled role context but
// never call a model, tool, process or external transport.
type programContextProvider struct{ requests []llm.CompletionRequest }

func (p *programContextProvider) Stream(_ context.Context, r llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	p.requests = append(p.requests, r)
	return func(yield func(llm.StreamEvent, error) bool) { yield(llm.StreamEvent{}, errors.New("fixture end")) }
}
func (p *programContextProvider) Complete(_ context.Context, r llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.requests = append(p.requests, r)
	return llm.Message{}, "", llm.Usage{}, errors.New("fixture end")
}

func TestProgramTaskRulesReachEveryRole(t *testing.T) {
	t.Setenv("ARTEX_SANDBOX", "off")
	f := programTaskFixture(t)
	v := saveReviewedPolicy(t, f, f.company, "Scope: example.com\nProhibited: denial of service\nCondition: keep all reports local")
	approveReportRules(t, f, f.company, v.PolicyVersionID)
	task := createProgramTask(t, f, v.PolicyVersionID)
	id, _ := strconv.ParseInt(task.ID, 10, 64)
	for _, role := range []string{"goals", "planner", "worker"} {
		t.Run(role, func(t *testing.T) {
			provider := new(programContextProvider)
			switch role {
			case "goals":
				_, _ = agent.DecomposeGoalsWithProvider(t.Context(), provider, t.TempDir(), programGoal, "fixture", nil, task.Store, id, true, 1000, "", nil)
			case "planner":
				p := agent.NewPlanner(provider, "fixture", t.TempDir(), nil, 100000, 1)
				p.SetNonStreaming(func() bool { return true })
				p.SetConstraintInject(func() bool { return false })
				_, _, _ = p.Plan(t.Context(), id, nil, task.Store, programGoal, nil, nil, nil)
			case "worker":
				p := agent.NewWorker(provider, "fixture", t.TempDir(), nil, 100000, 1)
				p.SetNonStreaming(func() bool { return true })
				p.SetConstraintInject(func() bool { return false })
				intentID, err := task.Store.AddIntent(map[string]any{"summary": programGoal}, 0, nil, "fixture")
				if err != nil {
					t.Fatal(err)
				}
				intent, err := task.Store.GetNode(intentID)
				if err != nil {
					t.Fatal(err)
				}
				_, _, _ = p.Execute(t.Context(), "fixture", id, nil, task.Store, intent, nil, nil, nil, nil)
			}
			if len(provider.requests) == 0 {
				t.Fatal("no provider request observed")
			}
			system := strings.Join(provider.requests[0].System, "\n")
			for _, text := range []string{"program_policy_document", "denial of service", "keep all reports local", "not automatically enforced action rules", fmt.Sprintf(`"policy_version_id":%d`, v.PolicyVersionID)} {
				if !strings.Contains(system, text) {
					t.Errorf("%s context omitted %q", role, text)
				}
			}
		})
	}
}
