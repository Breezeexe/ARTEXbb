package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/sandbox"
)

func TestDecideEndpointIgnoresActorFields(t *testing.T) {
	g := newGateServer(t)
	on := true
	task := g.newTask(t, db.TaskCreateOptions{TargetGate: &on})
	id, err := g.m.pg.CreateInterceptPending(0, 0, task.ID, "worker", "Bash", []byte(`{"command":"id"}`), "human only",
		&db.InterceptAudit{Correlation: "unavailable", InitialAction: "ask", ExecutionStatus: "not_started", HumanOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	code, body := g.do(t, "POST", fmt.Sprintf("/api/intercept/pending/%d/decide", id),
		`{"decision":"allowed","decided_by":"turbo","approver":"mallory","approver_addr":"93.184.216.66"}`)
	if code != 200 {
		t.Fatalf("decide: %d %v", code, body)
	}
	row, err := g.m.pg.GetInterceptDetail(id)
	if err != nil || row == nil || row.Status != "allowed" || row.DecidedBy != "human" || row.Audit == nil ||
		row.Audit.Approver != "ARTEX" || row.Audit.ApproverAddr != "192.0.2.1" {
		t.Fatalf("row = %+v audit=%+v, %v; want human, ARTEX, 192.0.2.1", row, row.Audit, err)
	}
}

func TestAgentScopeRequiresOperatorScopeApproval(t *testing.T) {
	g := newGateServer(t)
	on := true
	task := g.newTask(t, db.TaskCreateOptions{TargetGate: &on})
	taskID, _ := strconv.ParseInt(task.ID, 10, 64)

	if ts, err := g.m.pg.Assets().AddAgentScope(taskID, "subdomain", "agent.example.com", "agent", "agent"); err != nil || ts.ApprovedByOperator {
		t.Fatalf("AddAgentScope = %+v, %v; want unapproved", ts, err)
	}
	if err := g.m.pg.Assets().AddAutoScope(taskID, "subdomain", "auto.example.com", "", ""); err != nil {
		t.Fatal(err)
	}

	sandboxRequired(t)
	info := taskSandboxRunInfo(g.m.pg, t.TempDir(), task.ID)
	if len(info.ScopeDomains) != 0 || len(info.ScopeCIDRs) != 0 {
		t.Fatalf("task opened sandbox egress without operator approval: domains=%v cidrs=%v", info.ScopeDomains, info.ScopeCIDRs)
	}
	ctx := sandbox.WithResolver(agent.WithSandboxRunInfo(context.Background(), info), func(_ context.Context, host string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.50")}, nil
	})
	pol := agent.SandboxEgressPolicy(ctx)
	if _, err := pol.ResolveAndCheck(ctx, "agent.example.com"); err == nil {
		t.Fatal("unapproved agent domain allowed by sandbox egress")
	}

	// Operator approval opens egress cleanly.
	if _, err := g.m.pg.Assets().AddOperatorScope(taskID, "subdomain", "agent.example.com", "operator"); err != nil {
		t.Fatal(err)
	}
	if addr, err := pol.ResolveAndCheck(ctx, "agent.example.com"); err != nil || addr != netip.MustParseAddr("93.184.216.50") {
		t.Fatalf("operator-approved domain not allowed after reload: addr=%v err=%v", addr, err)
	}
}

func TestRetiredTurboRejectedBeforeMutation(t *testing.T) {
	g := newGateServer(t)
	on := true
	task := g.newTask(t, db.TaskCreateOptions{TargetGate: &on})
	scope := task.targetScope(0)
	ref := taskRef(t, task)
	conv, err := g.m.pg.CreateConversationGated("auto", "original", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	chat := db.TargetScopeRef{ConversationID: conv.ID}
	t.Cleanup(func() {
		_ = g.m.pg.DeleteConversation(conv.ID)
		_, _ = g.m.pg.Exec("DELETE FROM intercept_pending WHERE conversation_id=$1", conv.ID)
	})
	rows := []int64{
		openTargetRow(t, g.m.pg, ref, "pending.example.com", "192.0.2.1"),
		openTargetRow(t, g.m.pg, chat, "pending.example.com", "192.0.2.1"),
	}
	if _, err := g.m.pg.Assets().AddAgentScope(ref.TaskID, "subdomain", "pending.example.com", "fixture", "agent"); err != nil {
		t.Fatal(err)
	}
	count := func() [2]int {
		t.Helper()
		var n [2]int
		if err := g.m.pg.QueryRow("SELECT (SELECT count(*) FROM tasks), (SELECT count(*) FROM conversations)").Scan(&n[0], &n[1]); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count()
	conversationPath := fmt.Sprintf("/api/conversations/%d", conv.ID)
	for _, field := range []string{`"turbo":true`, `"turbo":false`, `"Turbo":null`, `"tur\u0062o":true`} {
		create := `{"goal":"` + gateTestGoal + `",` + field + `}`
		for _, tc := range []struct{ method, path, body string }{
			{"POST", "/api/tasks", create},
			{"POST", "/api/conversations", `{"agent_key":"auto",` + field + `}`},
			{"PATCH", "/api/tasks/" + task.ID, `{"target_gate":false,` + field + `}`},
			{"PATCH", conversationPath, `{"target_gate":false,` + field + `}`},
			{"PATCH", conversationPath + "/profile", `{` + field + `}`},
		} {
			if code, body := g.do(t, tc.method, tc.path, tc.body); code != 400 {
				t.Fatalf("%s %s %s: %d %v", tc.method, tc.path, field, code, body)
			}
		}
		for _, caller := range []intercept.TargetScope{scope, {ConversationID: conv.ID, Enabled: func() bool { return true }}} {
			res, err := g.s.toolSpawnTask().Call(intercept.WithTargetScope(t.Context(), caller), json.RawMessage(create), nil)
			if err != nil || !res.IsError {
				t.Fatalf("spawn %s: %s %v", field, res.Flatten(), err)
			}
		}
	}
	if got := count(); got != before {
		t.Fatalf("counts changed: %v -> %v", before, got)
	}
	if stored, err := g.m.pg.GetTask(ref.TaskID); err != nil || stored == nil || !stored.TargetGate || !scope.Enabled() {
		t.Fatalf("task gate changed: %+v %v", stored, err)
	}
	if stored, err := g.m.pg.GetConversation(conv.ID); err != nil || stored == nil || !stored.TargetGate || !stored.UpdatedAt.Equal(conv.UpdatedAt) {
		t.Fatalf("conversation changed: %+v %v", stored, err)
	}
	for _, id := range rows {
		if row, err := g.m.pg.GetInterceptPending(id); err != nil || row == nil || row.Status != "pending" || row.DecidedBy != "" {
			t.Fatalf("pending row changed: %+v %v", row, err)
		}
	}
	for _, owner := range []db.TargetScopeRef{ref, chat} {
		if pins, err := g.m.pg.ListTargetPins(owner); err != nil || len(pins) != 0 {
			t.Fatalf("pins: %+v %v", pins, err)
		}
	}
	if grants, err := g.m.pg.TaskEgressGrants(ref.TaskID); err != nil || len(grants) != 0 {
		t.Fatalf("grants: %+v %v", grants, err)
	}
}

func TestTaskAndConversationDTOsOmitTurbo(t *testing.T) {
	g := newGateServer(t)
	check := func(method, path, payload string, want int) map[string]any {
		t.Helper()
		code, body := g.do(t, method, path, payload)
		if code != want || body == nil {
			t.Fatalf("%s %s: %d %v", method, path, code, body)
		}
		for key := range body {
			if strings.Contains(strings.ToLower(key), "turbo") {
				t.Fatalf("%s exposes %s", path, key)
			}
		}
		return body
	}
	task := check("POST", "/api/tasks", `{"description":"fixture","extension":1,"goal":"`+gateTestGoal+`"}`, 201)
	id := task["id"].(string)
	g.cleanupTask(t, id)
	conv := check("POST", "/api/conversations", `{"agent_key":"auto","extension":1}`, 200)
	convID := int64(conv["id"].(float64))
	t.Cleanup(func() { _ = g.m.pg.DeleteConversation(convID) })
	for _, path := range []string{"/api/tasks/" + id, fmt.Sprintf("/api/conversations/%d", convID)} {
		if got := check("PATCH", path, `{"target_gate":true,"extension":1}`, 200); got["target_gate"] != true {
			t.Fatalf("patch %s: %v", path, got)
		}
	}
	check("GET", "/api/tasks/"+id, "", 200)
	for _, key := range []string{"tasks", "conversations"} {
		items, ok := check("GET", "/api/"+key, "", 200)[key].([]any)
		if !ok || len(items) == 0 {
			t.Fatalf("missing %s list", key)
		}
		for _, item := range items {
			if _, found := item.(map[string]any)["turbo"]; found {
				t.Fatalf("%s list contains retired field", key)
			}
		}
	}
	check("GET", "/api/target-gate/posture", "", 200)
	if code, _ := g.do(t, "GET", "/api/intercept/history?decided_by=turbo", ""); code != 400 {
		t.Fatalf("retired actor filter: %d", code)
	}
}

func TestRetiredScopeIsSeparateFromGrants(t *testing.T) {
	g := newGateServer(t)
	task := g.newTask(t, db.TaskCreateOptions{})
	other := g.newTask(t, db.TaskCreateOptions{})
	id := taskRef(t, task).TaskID
	if _, err := g.m.pg.Exec(`INSERT INTO task_relations(task_id,source_task_id) VALUES($1,$2)`, taskRef(t, other).TaskID, id); err != nil {
		t.Fatal(err)
	}
	if _, err := g.m.pg.Exec(`INSERT INTO retired_task_scope(task_id,scope_id,snapshot)
VALUES ($1,7,jsonb_build_object('task_id',$1::bigint,'id',7,'kind','subdomain','domain','old.test',
    'approved_by_operator',true,'source','turbo'))`, id); err != nil {
		t.Fatal(err)
	}
	path := "/api/tasks/" + task.ID + "/scope"
	for _, url := range []string{path, "/api/tasks/" + other.ID + "/scope?history=1"} {
		if code, body := g.do(t, "GET", url, ""); code != 200 || strings.Contains(fmt.Sprint(body), "old.test") {
			t.Fatalf("scope audit leaked into %s: %d %v", url, code, body)
		}
	}
	code, body := g.do(t, "GET", path+"?history=1", "")
	history, _ := body["retired_scope"].([]any)
	if code != 200 || len(history) != 1 {
		t.Fatalf("missing audit: %d %v", code, body)
	}
	row := history[0].(map[string]any)
	if _, live := row["approved_by_operator"]; live || row["source"] != "turbo" || row["value"] != "old.test" {
		t.Fatalf("invalid audit projection: %v", row)
	}
	if strings.Contains(fmt.Sprint(body["scope"], body["egress"]), "old.test") {
		t.Fatal("retired scope was presented as a live entry")
	}
}
