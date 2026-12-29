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
			version := approve("Scope: First")
			id := policyTask(t, f, f.company, version)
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
			if (readErr == nil && state.Runnable()) != (scenario == "current") {
				t.Errorf("planning retry: state=%+v err=%v", state, readErr)
			}

			// A new manager, interceptor, engine and local HTTP session. The
			// only thing shared with the old session is durable storage.
			m := &Manager{pg: f.pg, assets: f.pg.Assets(), dir: t.TempDir(), tasks: map[string]*Task{}, interceptor: intercept.New(f.pg)}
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
			if scenario == "current" {
				if !s.engine.Started(task.ID) || runner.checks != 1 {
					t.Fatalf("current control: started=%v calls=%d", s.engine.Started(task.ID), runner.checks)
				}
				return
			}
			WithLocalWorkspace(netip.MustParseAddr("172.29.0.1"))(s)
			h := s.Handler()
			token := openWorkspace(t, h)
			workspaceHTTP(t, h, workspaceRequest("POST", "/api/active", token, fmt.Sprintf(`{"id":%q}`, task.ID)), 200)
			if s.engine.Started(task.ID) || !s.engine.IsPaused(task.ID) || runner.checks != 0 {
				t.Errorf("started=%v paused=%v runner calls=%d", s.engine.Started(task.ID), s.engine.IsPaused(task.ID), runner.checks)
			}
			if claimed, _ := task.Store.ClaimIntent(intent, "local"); claimed {
				t.Error("queued action obtained a lease without current authorization")
			}
			path := "/api/tasks/" + task.ID
			status := 409
			if scenario == "unavailable" {
				status = 503
			}
			workspaceHTTP(t, h, workspaceRequest("GET", path+"/scope", token, ""), status)
			workspaceHTTP(t, h, workspaceRequest("POST", path+"/scope", token, `{"kind":"subdomain","value":"prior.example.test"}`), status)
			list := workspaceHTTP(t, h, workspaceRequest("GET", path+"/target-pins", token, ""), 200)
			pins := readPolicyResponse[struct{ Pins []db.TargetPin }](t, list).Pins
			if len(pins) != 1 || pins[0].Status == db.TargetPinActive || pins[0].Host != "prior.example.test" {
				t.Errorf("expected a historical pin, got %+v", pins)
			}
			got := readPolicyResponse[documentResponse](t, workspaceHTTP(t, h, workspaceRequest("GET", docPath, token, ""), 200))
			if got != document {
				t.Error("restart changed the saved document")
			}
			if after, err := task.Store.GetNode(fact); err != nil || !reflect.DeepEqual(before, after) {
				t.Errorf("restart changed the saved fact: %v", err)
			}
		})
	}
}
