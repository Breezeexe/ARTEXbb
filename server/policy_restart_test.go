package server

import (
	"context"
	"fmt"
	"net/netip"
	"reflect"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/sandbox"
)

// The first interaction with the runner is synchronous, before any worker
// starts. No agent, subprocess, DNS or external transport is needed.
type restartRunner struct {
	stubSandboxClient
	checks int
}

func (r *restartRunner) Health(context.Context) (sandbox.HealthResponse, error) {
	r.checks++
	return sandbox.HealthResponse{OK: true, Docker: true}, nil
}

func TestPolicyRestart(t *testing.T) {
	for _, scenario := range []string{"current", "revoked", "replaced", "unavailable"} {
		t.Run(scenario, func(t *testing.T) {
			f := newPolicyHTTPFixture(t)
			approve := func(source string) int64 {
				v := saveReviewedPolicy(t, f, f.company, source).PolicyVersionID
				approveReportRules(t, f, f.company, v)
				return v
			}
			version := approve("Scope: prior.example.test\nScope: 8.8.8.0/24")
			id := policyTask(t, f, f.company, version)
			process := queuedPolicyCall(t, f, id)
			process(1)
			row, err := f.pg.GetTask(id)
			if err != nil {
				t.Fatal(err)
			}
			store := f.pg.Exploration(row.ExplorationID)
			docPath, _, _, document := createDocumentHistory(t, f)
			fact, err := store.AddNode("fact", map[string]any{"text": "saved fact"}, 1, "confirmed", "worker", nil)
			if err != nil {
				t.Fatal(err)
			}
			before, err := store.GetNode(fact)
			if err != nil || before == nil {
				t.Fatalf("read fixture fact: %v", err)
			}
			intent, err := store.AddIntent(map[string]any{"summary": "formerly allowed"}, 1, nil, "planner")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.AppendActivity(db.Activity{Kind: "text", Worker: "planner", Summary: "Previously approved: allow"}); err != nil {
				t.Fatal(err)
			}
			if err := f.pg.CheckTaskPolicy(t.Context(), id); err != nil {
				t.Fatal(err)
			}
			if _, err := f.pg.Assets().AddOperatorScope(id, "subdomain", "prior.example.test", "fixture"); err != nil {
				t.Fatal(err)
			}
			f.exec(t, "INSERT INTO target_pins(task_id,host,pinned_ips) VALUES ($1,'prior.example.test','{192.0.2.1}')", id)
			dir := t.TempDir()
			rule, err := f.pg.Assets().CreateTaskInterceptRule(id, "allow", "cidr", "192.0.2.0/24", "", true)
			if err != nil {
				t.Fatal(err)
			}
			writeEgressLog(t, dir, i64s(id), []string{egressLine(1)})
			switch scenario {
			case "revoked":
				f.expect(t, 200, "POST", policyPath(f.company, policySuffix(version)+"/revoke"), policyRevokeBody)
			case "replaced":
				approve("Scope: Replacement")
			case "unavailable":
				// Only the authoritative read fails. Documents and facts are still accessible.
				f.exec(t, "ALTER FUNCTION public.current_program_policy(bigint) RENAME TO offline")
			}

			state, readErr := store.PersistedTaskRunState(t.Context())
			if (readErr != nil) != (scenario == "unavailable") || (readErr == nil && state.Runnable()) != (scenario == "current") {
				t.Errorf("planning retry: state=%+v err=%v", state, readErr)
			}

			// A new manager, interceptor, engine and local HTTP session. The
			// only thing shared with the old session is durable storage.
			m := &Manager{pg: f.pg, assets: f.pg.Assets(), dir: dir, tasks: map[string]*Task{}, interceptor: intercept.New(f.pg)}
			s := newAdmissionTestServer(m, func(*Task) bool { return false })
			s.ctx = t.Context()
			defer s.engine.StopTask(i64s(id))
			runner := new(restartRunner)
			s.engine.SetSandbox(runner, sandbox.ModeRequired, m.dir)
			s.restoreTaskRuntimes()
			task, ok := m.Task(i64s(id))
			if !ok {
				t.Fatal("task history missing after restart")
			}
			rec := callTaskEgress(s, task.ID)
			egress := decodeTaskEgress(t, rec)
			if rec.Header().Get("Cache-Control") != "no-store" || len(egress.Entries) != 1 || egress.Entries[0].Decision != "allow" {
				t.Error("expected an uncached response with the original audit decision")
			}
			if scenario == "current" {
				if egress.AllowRuleCount != 0 || len(egress.Domains) != 1 || len(egress.CIDRs) != 1 {
					t.Errorf("missing control grants: %+v", egress)
				}
				if !s.engine.Started(task.ID) || runner.checks != 1 {
					t.Fatalf("current control: started=%v calls=%d", s.engine.Started(task.ID), runner.checks)
				}
				return
			}
			if egress.ScopeError == "" || egress.AllowRuleCount != 0 || len(egress.Domains) != 0 || len(egress.CIDRs) != 0 {
				t.Errorf("stale authorization: %+v", egress)
			}
			WithLocalWorkspace(netip.MustParseAddr("172.29.0.1"))(s)
			h := s.Handler()
			token := openWorkspace(t, h)
			workspaceHTTP(t, h, workspaceRequest("POST", "/api/active", token, fmt.Sprintf(`{"id":%q}`, task.ID)), 200)
			if s.engine.Started(task.ID) || !s.engine.IsPaused(task.ID) || runner.checks != 0 {
				t.Errorf("started=%v paused=%v runner calls=%d", s.engine.Started(task.ID), s.engine.IsPaused(task.ID), runner.checks)
			}
			process(0)
			if claimed, err := task.Store.ClaimIntent(intent, "local"); claimed || (err != nil) != (scenario == "unavailable") {
				t.Errorf("queued action after restart: claimed=%v err=%v", claimed, err)
			}
			path := "/api/tasks/" + task.ID
			status := 409
			if scenario == "unavailable" {
				status = 503
			}
			workspaceHTTP(t, h, workspaceRequest("GET", path+"/scope", token, ""), status)
			workspaceHTTP(t, h, workspaceRequest("POST", path+"/scope", token, `{"kind":"subdomain","value":"prior.example.test"}`), status)
			workspaceHTTP(t, h, workspaceRequest("GET", path+"/intercept-rules", token, ""), status)
			rulePath := path + "/intercept-rules/" + i64s(rule.ID)
			workspaceHTTP(t, h, workspaceRequest("POST", rulePath+"/toggle", token, `{"enabled":false}`), status)
			workspaceHTTP(t, h, workspaceRequest("DELETE", rulePath, token, ""), status)
			// Simulate a writer that passed its HTTP preflight before the policy
			// transition above but reached storage only after that transition.
			editor := f.pg.Assets()
			if _, err := editor.CreateTaskInterceptRule(id, "allow", "cidr", "192.0.2.0/25", "", true); err == nil {
				t.Error("stale editor added a rule")
			}
			if _, err := editor.UpdateTaskInterceptRule(id, rule.ID, "allow", "cidr", "192.0.2.0/25", "", true); err == nil {
				t.Error("stale editor changed a rule")
			}
			if err := editor.ToggleTaskInterceptRule(id, rule.ID, false); err == nil {
				t.Error("stale editor toggled a rule")
			}
			if deleted, _ := editor.DeleteTaskInterceptRule(id, rule.ID); deleted {
				t.Error("stale editor removed a rule")
			}
			saved, err := f.pg.Assets().ListTaskInterceptRules(id)
			if err != nil || len(saved) != 1 || !reflect.DeepEqual(saved[0], rule) {
				t.Errorf("stored rule changed without authorization: %+v, %v", saved, err)
			}
			history := readPolicyResponse[struct {
				Scope  []db.TaskScope
				Egress []db.ScopeEgress
			}](t, workspaceHTTP(t, h, workspaceRequest("GET", path+"/scope?history=1", token, ""), 200))
			if len(history.Scope) != 1 || history.Scope[0].Domain != "prior.example.test" || len(history.Egress) != 0 {
				t.Errorf("expected preserved inventory without live grants: %+v", history)
			}
			list := workspaceHTTP(t, h, workspaceRequest("GET", path+"/target-pins", token, ""), 200)
			pins := readPolicyResponse[struct{ Pins []db.TargetPin }](t, list).Pins
			if len(pins) != 1 || pins[0].Status == db.TargetPinActive || pins[0].Host != "prior.example.test" {
				t.Errorf("expected a historical pin, got %+v", pins)
			}
			got := readPolicyResponse[documentResponse](t, workspaceHTTP(t, h, workspaceRequest("GET", docPath, token, ""), 200))
			if got != document {
				t.Error("restart changed the saved document")
			}
			facts := readPolicyResponse[struct{ Items []TaskNodeDTO }](t, workspaceHTTP(t, h,
				workspaceRequest("GET", "/api/exploration/nodes?kind=fact&task="+task.ID, token, ""), 200))
			if len(facts.Items) != 1 || facts.Items[0] != taskNodeDTO(before) {
				t.Errorf("fact no longer readable through the workspace: %+v", facts.Items)
			}
			if after, err := task.Store.GetNode(fact); err != nil || !reflect.DeepEqual(before, after) {
				t.Errorf("restart changed the saved fact: %v", err)
			}
		})
	}
}
