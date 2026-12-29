package intercept

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

func detailOf(t *testing.T, d *db.DB, id int64) *db.InterceptDetail {
	t.Helper()
	row, err := d.GetInterceptDetail(id)
	if err != nil || row == nil || row.Audit == nil {
		t.Fatalf("row %d = %+v, %v", id, row, err)
	}
	return row
}

// classicRow waits for the one open classic ask of the task and returns its id.
func classicRow(t *testing.T, d *db.DB, taskID string) int64 {
	t.Helper()
	var id int64
	eventually(t, "the classic ask", func() bool {
		return d.QueryRow(`SELECT id FROM intercept_pending WHERE task_id=$1 AND status='pending' AND target_key IS NULL`, taskID).Scan(&id) == nil
	})
	return id
}

func handleAsk(ctx context.Context, ic *Interceptor, dec Decision, tool string, input []byte) <-chan bool {
	out := make(chan bool, 1)
	go func() { out <- ic.HandleAsk(ctx, 0, dec, tool, input) }()
	return out
}

func boolResult(t *testing.T, ch <-chan bool, within time.Duration) bool {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(within):
		t.Fatalf("the ask is still waiting after %v", within)
		return false
	}
}

func askStillWaiting(t *testing.T, ch <-chan bool) {
	t.Helper()
	select {
	case v := <-ch:
		t.Fatalf("the ask returned %v, want it still waiting", v)
	case <-time.After(4 * targetPollInterval):
	}
}

func rankedRules(rules ...db.InterceptRule) *Interceptor {
	ic := New(nil)
	for n := range rules {
		rules[n].ID, rules[n].Enabled, rules[n].Priority = int64(n+1), true, 1000-n
		rules[n].MatchTarget, rules[n].Name = "tool_input", fmt.Sprintf("%s %s", rules[n].Action, rules[n].Pattern)
	}
	ic.SetRulesForTest(rules)
	return ic
}

// An ask that outranks a matching deny remains marked human-only.
func TestAskOutrankingMatchingDenyIsHumanOnly(t *testing.T) {
	ic := rankedRules(
		db.InterceptRule{MatchType: "string", Pattern: "fixture", Action: "ask"},
		db.InterceptRule{MatchType: "argv", Pattern: `["echo"]`, Action: "deny"},
	)
	dec, ok := ic.Match("Bash", bashInput("echo fixture"))
	if !ok || dec.Action != "ask" || dec.RuleID != 1 || !dec.HumanOnly {
		t.Fatalf("decision = %+v, %v; want the ask of rule 1, human-only", dec, ok)
	}
}

// An ask rule that outranks a deny argv rule which only may match is human-only.
func TestAskOutrankingPossibleDenyIsHumanOnly(t *testing.T) {
	ic := rankedRules(
		db.InterceptRule{MatchType: "string", Pattern: "-p 80", Action: "ask"},
		db.InterceptRule{MatchType: "argv", Pattern: `["nmap"]`, Action: "deny"},
	)
	dec, ok := ic.Match("Bash", bashInput("$CMD -p 80 x"))
	if !ok || dec.Action != "ask" || dec.RuleID != 1 || !dec.HumanOnly {
		t.Fatalf("decision = %+v, %v; want the ask of rule 1, human-only", dec, ok)
	}
	// The same ask with no deny rule below it stays plain.
	dec, ok = rankedRules(db.InterceptRule{MatchType: "string", Pattern: "-p 80", Action: "ask"}).Match("Bash", bashInput("$CMD -p 80 x"))
	if !ok || dec.Action != "ask" || dec.HumanOnly {
		t.Fatalf("lone ask = %+v, %v; want a plain ask", dec, ok)
	}
}

// An allow rule that outranks a deny rule still allows, as before: the marker
// only ever applies to an ask.
func TestAllowOutrankingDenyUnchanged(t *testing.T) {
	ic := rankedRules(
		db.InterceptRule{MatchType: "string", Pattern: "nmap", Action: "allow"},
		db.InterceptRule{MatchType: "argv", Pattern: `["nmap"]`, Action: "deny"},
	)
	dec, ok := ic.Match("Bash", bashInput("nmap -p 80 x"))
	if !ok || dec.Action != "allow" || dec.RuleID != 1 || dec.HumanOnly {
		t.Fatalf("decision = %+v, %v; want the allow of rule 1, unchanged", dec, ok)
	}
}

func TestTaskRequestsWaitForManualDecisions(t *testing.T) {
	d := targetTestDB(t)
	ic, _ := pgGate(t, d)
	scope := taskScope(t, d, ic, 10*time.Second)
	ctx := WithTargetScope(WithTaskContext(t.Context(), scope.TaskID, "worker", nil), scope)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	classic := handleAsk(ctx, ic, Decision{Action: "ask"}, "Bash", bashInput("echo fixture"))
	classicID := classicRow(t, d, scope.TaskID)
	targetResult := request(ctx, ic, scope, nil, target("app.example.com", 443, "93.184.216.7"))
	targetID := oneOpenRow(t, d, scope)
	eventually(t, "both requests to register waiters", func() bool {
		return waiters(ic, classicID) == 1 && waiters(ic, targetID) == 1
	})
	askStillWaiting(t, classic)
	select {
	case res := <-targetResult:
		t.Fatalf("target returned before operator decision: %+v", res)
	default:
	}

	for _, id := range []int64{classicID, targetID} {
		row := detailOf(t, d, id)
		if row.Status != "pending" || row.DecidedBy != "" || row.DecidedAt != nil || row.Audit.EffectiveAction == "allow" {
			t.Fatalf("unexpected approval: %+v audit=%+v", row.InterceptPending, row.Audit)
		}
	}
	if got := pins(t, d, scope); len(got) != 0 {
		t.Fatalf("pins = %+v, want none", got)
	}
	if grants, err := d.TaskEgressGrants(scope.dbRef(t).TaskID); err != nil || len(grants) != 0 {
		t.Fatalf("grants = %+v, %v; want none", grants, err)
	}

	if err := ic.Decide(classicID, false, "operator", ""); err != nil {
		t.Fatal(err)
	}
	if boolResult(t, classic, 5*time.Second) {
		t.Fatal("operator denial released the ask")
	}
	if err := ic.Decide(targetID, true, "operator", ""); err != nil {
		t.Fatal(err)
	}
	if r := result(t, targetResult); r.Code != "" {
		t.Fatalf("manual approval failed: %+v", r)
	}
	if err := ic.Decide(targetID, true, "other", ""); !errors.Is(err, ErrAlreadyDecided) {
		t.Fatalf("repeat approval: got %v, want %v", err, ErrAlreadyDecided)
	}
	row := detailOf(t, d, targetID)
	if row.DecidedBy != "human" || row.Audit.Approver != "operator" {
		t.Fatalf("manual provenance changed: %+v audit=%+v", row.InterceptPending, row.Audit)
	}
	if got := pins(t, d, scope); len(got) != 1 || got[0].DecidedBy != "operator" {
		t.Fatalf("pins = %+v, want one operator pin", got)
	}
}

// Build a pre-removal archive fixture and pass it through the real restore.
func restoreHistoricalDecision(t *testing.T, d *db.DB, scope TargetScope) int64 {
	t.Helper()
	taskID := scope.dbRef(t).TaskID
	if err := d.EnsureLLMRecordsTable(); err != nil {
		t.Fatal(err)
	}
	if err := d.EnsureLLMUsageTable(); err != nil {
		t.Fatal(err)
	}
	if err := d.SetPaused(taskID, true); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := d.QueryRow(`INSERT INTO intercept_pending
(task_id, tool_name, target_key, status, created_at, audit)
VALUES ($1, 'fixture', 'app.example.com:443', 'allowed', '2020-01-01',
'{"effective_action":"allow"}') RETURNING id`, scope.TaskID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	archive, err := d.QueueTaskArchive(taskID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM task_archives WHERE id=$1`, archive.ID) })
	claim := func() {
		t.Helper()
		if job, err := d.ClaimTaskArchiveJob(t.Context()); err != nil || job == nil || job.ID != archive.ID {
			t.Fatalf("claim archive: %+v, %v", job, err)
		}
	}
	claim()
	snapshot, err := d.SnapshotTaskArchive(taskID)
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(snapshot.Tables["intercept_pending"], &rows); err != nil || len(rows) != 1 {
		t.Fatalf("archived approvals: %d, %v", len(rows), err)
	}
	rows[0]["decided_by"] = db.DecidedByTurbo
	snapshot.Tables["intercept_pending"], err = json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteTaskArchive(archive.ID, snapshot, "fixture", "test", 1, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := d.QueueTaskArchiveRestore(archive.ID); err != nil {
		t.Fatal(err)
	}
	claim()
	if _, err := d.RestoreTaskArchive(archive.ID, snapshot, 0); err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteTaskArchiveRestore(archive.ID); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestHistoricalTurboDecisionIsNotApproval(t *testing.T) {
	d := targetTestDB(t)
	ic, _ := pgGate(t, d)
	scope := taskScope(t, d, ic, 0)
	id := restoreHistoricalDecision(t, d, scope)
	row := detailOf(t, d, id)
	if savedAskAllowed(row) || ic.targetAllowed(id) {
		t.Fatalf("historical record granted approval: %+v", row)
	}
	if got := ic.awaitTarget(t.Context(), id, nil, nil, nil); got != "denied" {
		t.Fatalf("wait returned %q, want denied", got)
	}
	row = detailOf(t, d, id)
	if row.Status != "allowed" || row.DecidedBy != db.DecidedByTurbo || row.Audit.EffectiveAction != "allow" {
		t.Fatalf("historical record was rewritten: %+v", row)
	}
}

func TestSavedAskAllowedUsesSettledStatus(t *testing.T) {
	for _, tc := range []struct {
		name, status, actor, action string
		want                        bool
	}{
		{"manual approval", "allowed", "human", "", true},
		{"manual denial with stale audit", "denied", "human", "allow", false},
		{"pending with stale audit", "pending", "", "allow", false},
		{"timeout allows", "timeout", "system", "allow", true},
		{"timeout denies", "timeout", "system", "deny", false},
		{"timeout without audit", "timeout", "system", "", false},
		{"historical approval", "allowed", db.DecidedByTurbo, "allow", false},
		{"historical timeout", "timeout", db.DecidedByTurbo, "allow", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := &db.InterceptDetail{}
			row.Status, row.DecidedBy = tc.status, tc.actor
			if tc.action != "" {
				row.Audit = &db.InterceptAudit{EffectiveAction: tc.action}
			}
			if got := savedAskAllowed(row); got != tc.want {
				t.Fatalf("allowed = %v, want %v", got, tc.want)
			}
		})
	}
}

func assertWaitingApproval(t *testing.T, d *db.DB, id int64) *db.InterceptDetail {
	t.Helper()
	row := detailOf(t, d, id)
	if row.Status != "pending" || row.DecidedBy != "" || row.DecidedAt != nil || row.Audit.EffectiveAction == "allow" {
		t.Fatalf("unexpected approval: %+v audit=%+v", row.InterceptPending, row.Audit)
	}
	return row
}

func TestConversationRequestsWaitForManualDecisions(t *testing.T) {
	d := targetTestDB(t)
	ic, _ := pgGate(t, d)
	conv, err := d.CreateConversationGated("mainagent", "manual decision fixture", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = d.DeleteConversation(conv.ID)
		_, _ = d.Exec(`DELETE FROM target_pins WHERE conversation_id=$1`, conv.ID)
	})
	scope := TargetScope{ConversationID: conv.ID, Enabled: func() bool { return true },
		WaitBound: 10 * time.Second, Interceptor: ic}
	ctx, cancel := context.WithCancel(WithTargetScope(t.Context(), scope))
	defer cancel()

	classic := make(chan bool, 1)
	go func() {
		classic <- ic.HandleAsk(ctx, conv.ID, Decision{Action: "ask"}, "Bash", bashInput("echo fixture"))
	}()
	targetResult := request(ctx, ic, scope, nil, target("chat.example.com", 443, "93.184.216.7"))
	targetID := oneOpenRow(t, d, scope)
	var classicID int64
	eventually(t, "both conversation waiters to register", func() bool {
		err := d.QueryRow(`SELECT id FROM intercept_pending WHERE conversation_id=$1 AND status='pending' AND target_key IS NULL`, conv.ID).Scan(&classicID)
		return err == nil && waiters(ic, classicID) == 1 && waiters(ic, targetID) == 1
	})
	askStillWaiting(t, classic)
	stillWaiting(t, targetResult)
	for _, id := range []int64{classicID, targetID} {
		row := assertWaitingApproval(t, d, id)
		if row.ConversationID == nil || *row.ConversationID != conv.ID || row.TaskID != nil {
			t.Fatalf("approval belongs to wrong scope: %+v", row.InterceptPending)
		}
		if err := ic.Decide(id, true, "operator", ""); err != nil {
			t.Fatal(err)
		}
		row = detailOf(t, d, id)
		if row.Status != "allowed" || row.DecidedBy != "human" || row.Audit.Approver != "operator" {
			t.Fatalf("operator decision not recorded: %+v audit=%+v", row.InterceptPending, row.Audit)
		}
		// The first decision was for the classic ask, which must not create a pin.
		if id == classicID {
			if got := pins(t, d, scope); len(got) != 0 {
				t.Fatalf("pins before target approval = %+v, want none", got)
			}
		}
	}
	if !boolResult(t, classic, 5*time.Second) {
		t.Fatal("classic ask did not accept operator approval")
	}
	if got := result(t, targetResult); got.Code != "" {
		t.Fatalf("target approval: %+v", got)
	}
	if got := pins(t, d, scope); len(got) != 1 || got[0].DecidedBy != "operator" {
		t.Fatalf("pins = %+v, want one operator pin", got)
	}
}

func TestHumanOnlyClassicApprovalPreservesAudit(t *testing.T) {
	d := targetTestDB(t)
	ic, _ := pgGate(t, d)
	scope := taskScope(t, d, ic, 10*time.Second)
	ctx := WithTargetScope(WithTaskContext(t.Context(), scope.TaskID, "worker", nil), scope)
	for _, tc := range []struct {
		name, tool, input string
		match             func(string, []byte) (Decision, bool)
	}{
		{"persistence", "create_custom_tool", `{"name":"fixture","kind":"http"}`, ic.MatchPersistence},
		{"finding status", FindingStatusTool, `{"finding_ids":[7],"status":"confirmed"}`, ic.MatchFindingStatusApproval},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			input := []byte(tc.input)
			dec, ok := tc.match(tc.tool, input)
			if !ok || dec.Action != "ask" || !dec.HumanOnly {
				t.Fatalf("built-in decision = %+v, %v; want human-only ask", dec, ok)
			}
			asked := handleAsk(ctx, ic, dec, tc.tool, input)
			id := classicRow(t, d, scope.TaskID)
			eventually(t, "classic waiter to register", func() bool { return waiters(ic, id) == 1 })
			askStillWaiting(t, asked)
			if row := assertWaitingApproval(t, d, id); !row.Audit.HumanOnly {
				t.Fatalf("pending audit = %+v, want human-only", row.Audit)
			}
			if err := ic.Decide(id, true, "operator", ""); err != nil {
				t.Fatal(err)
			}
			if !boolResult(t, asked, 5*time.Second) {
				t.Fatal("operator approval did not release the ask")
			}
			row := detailOf(t, d, id)
			if row.Status != "allowed" || row.DecidedBy != "human" || row.Audit.Approver != "operator" || !row.Audit.HumanOnly {
				t.Fatalf("decided row = %+v audit=%+v; want human approval and human-only mark", row.InterceptPending, row.Audit)
			}
		})
	}
}

func TestHumanOnlyMergedTargetWaitersShareOneManualPin(t *testing.T) {
	d := targetTestDB(t)
	ic, _ := pgGate(t, d)
	scope := taskScope(t, d, ic, 10*time.Second)
	ctx, cancel := context.WithCancel(WithTargetScope(t.Context(), scope))
	defer cancel()
	merged := askRule(t, d, false, 0, "deny")
	merged.HumanOnly = true
	tgt := target("app.example.com", 443, "93.184.216.7")
	first := request(ctx, ic, scope, &merged, tgt)
	id := oneOpenRow(t, d, scope)
	eventually(t, "first waiter to register", func() bool { return waiters(ic, id) == 1 })
	second := request(ctx, ic, scope, nil, tgt)
	eventually(t, "second waiter to attach", func() bool { return waiters(ic, id) == 2 })
	stillWaiting(t, first)
	stillWaiting(t, second)
	if row := assertWaitingApproval(t, d, id); !row.Audit.MergedAsk || !row.Audit.HumanOnly {
		t.Fatalf("audit = %+v, want merged human-only ask", row.Audit)
	}
	if got := pins(t, d, scope); len(got) != 0 {
		t.Fatalf("pins before manual decision = %+v", got)
	}
	if err := ic.Decide(id, true, "operator", ""); err != nil {
		t.Fatal(err)
	}
	if got := result(t, first); got.Code != "" || !got.AskMerged {
		t.Fatalf("creating call: %+v", got)
	}
	if got := result(t, second); got.Code != "" {
		t.Fatalf("attached call: %+v", got)
	}
	row := detailOf(t, d, id)
	if row.DecidedBy != "human" || !row.Audit.MergedAsk || !row.Audit.HumanOnly {
		t.Fatalf("decided row = %+v audit=%+v", row.InterceptPending, row.Audit)
	}
	if onlyTargetRow(t, d, scope) != id {
		t.Fatal("attached call changed the request")
	}
	if got := pins(t, d, scope); len(got) != 1 || got[0].DecidedBy != "operator" {
		t.Fatalf("pins = %+v, want one operator pin", got)
	}
}

func TestClassicAskTimeoutAllowAndCancellation(t *testing.T) {
	d := targetTestDB(t)
	ic, _ := pgGate(t, d)
	for _, tc := range []struct {
		name, status, action string
		cancel, allow        bool
	}{
		{"configured timeout", "timeout", "allow", false, true},
		{"cancelled", "denied", "deny", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope := taskScope(t, d, ic, 10*time.Second)
			ctx, cancel := context.WithCancel(WithTaskContext(t.Context(), scope.TaskID, "worker", nil))
			defer cancel()
			dec := Decision{Action: "ask", TimeoutEnabled: true, TimeoutSeconds: 1, TimeoutAction: "allow"}
			if tc.cancel {
				dec.TimeoutSeconds = 60
			}
			ask := handleAsk(ctx, ic, dec, "Bash", bashInput("echo fixture"))
			id := classicRow(t, d, scope.TaskID)
			if tc.cancel {
				cancel()
			}
			if got := boolResult(t, ask, 5*time.Second); got != tc.allow {
				t.Fatalf("allowed=%v, want %v", got, tc.allow)
			}
			row := detailOf(t, d, id)
			if row.Status != tc.status || row.DecidedBy != "system" || row.Audit.EffectiveAction != tc.action || row.Audit.Approver != "" {
				t.Fatalf("unexpected decision: %+v audit=%+v", row.InterceptPending, row.Audit)
			}
			if got := pins(t, d, scope); len(got) != 0 {
				t.Fatalf("unexpected pins: %+v", got)
			}
		})
	}
}
