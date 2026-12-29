package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

type accessHistoryResponse struct {
	Events []struct {
		ID              int64     `json:"id"`
		CompanyID       int64     `json:"company_id"`
		PolicyVersionID int64     `json:"policy_version_id"`
		Revision        int64     `json:"revision"`
		DecidedAt       time.Time `json:"decided_at"`
		Source          string    `json:"source"`
		Action          string    `json:"action"`
		Outcome         string    `json:"outcome"`
		Reason          string    `json:"reason"`
		TaskID          int64     `json:"task_id,omitempty"`
		RequestID       int64     `json:"request_id,omitempty"`
		TargetRef       string    `json:"target_ref,omitempty"`
	} `json:"events"`
	NextBefore int64 `json:"next_before,omitempty"`
}

func accessHistory(t *testing.T, f *policyHTTPFixture, company int64, query string) accessHistoryResponse {
	t.Helper()
	w := f.expect(t, 200, "GET", policyPath(company, "/access-history")+query, "")
	for _, marker := range []string{policyDocumentMarker, policyReasonMarker, "private-fixture", f.token} {
		if bytes.Contains(w.Body.Bytes(), []byte(marker)) {
			t.Fatal("private data exposed in access history")
		}
	}
	var result accessHistoryResponse
	dec := json.NewDecoder(w.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&result); err != nil || result.Events == nil {
		t.Fatalf("invalid history projection: %v", err)
	}
	for i, event := range result.Events {
		if event.ID <= 0 || event.CompanyID != company || event.PolicyVersionID <= 0 || event.Revision <= 0 || event.DecidedAt.IsZero() {
			t.Fatal("missing decision provenance")
		}
		if i > 0 && result.Events[i-1].DecidedAt.Before(event.DecidedAt) {
			t.Fatal("newest decisions must come first")
		}
	}
	return result
}

func TestProgramAccessHistoryPolicy(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	v := createTestHTTPPolicy(t, f)
	path := policyPath(f.company, policySuffix(v.PolicyVersionID))
	if len(accessHistory(t, f, f.company, "").Events) != 0 {
		t.Fatal("a draft is not an access decision")
	}
	f.expect(t, 200, "POST", path+"/approve", policyApproveBody)
	f.expect(t, 200, "POST", path+"/revoke", policyRevokeBody)
	rows := accessHistory(t, f, f.company, "").Events
	if len(rows) != 2 || rows[0].Outcome != "revoked" || rows[0].Reason != "policy_revoked" ||
		rows[1].Outcome != "allowed" || rows[1].Reason != "policy_approved" {
		t.Fatal("revocation must not replace the original approval")
	}
	for _, event := range rows {
		if event.Source != "operator" || event.Action != "policy" || event.Revision != 1 ||
			event.PolicyVersionID != v.PolicyVersionID || event.TaskID != 0 || event.RequestID != 0 {
			t.Fatal("incorrect policy attribution")
		}
	}
	if len(accessHistory(t, f, f.other, "").Events) != 0 {
		t.Fatal("foreign policy decisions visible")
	}
}

func TestProgramAccessHistoryDecisionsSurviveRestart(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	v := createTestHTTPPolicy(t, f)
	path := policyPath(f.company, policySuffix(v.PolicyVersionID))
	f.expect(t, 200, "POST", path+"/approve", policyApproveBody)
	task := policyTask(t, f, f.company, v.PolicyVersionID)
	scope := db.TargetScopeRef{TaskID: task}
	f.exec(t, "UPDATE public.tasks SET target_gate=true WHERE id=$1", task)
	request := openTargetRow(t, f.pg, scope, "private-fixture.example", "192.0.2.1")
	pin, ok, err := f.pg.ResolveTargetRequest(request, true, "private-fixture-operator", "private-fixture-address")
	if err != nil || !ok || pin == nil {
		t.Fatalf("local decision: %v", err)
	}
	denial, err := f.pg.LogTargetDecision(db.TargetDecision{
		Scope: scope, ToolName: "private-fixture-tool", ToolInput: []byte(`{"token":"private-fixture"}`),
		Status: "denied", Reason: "private-fixture-reason",
		Audit: &db.InterceptAudit{UserMessage: "private-fixture-message",
			Targets: []db.InterceptTarget{{Outcome: "rule_blocked", Host: "private-fixture.example", Port: 443}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pg.RevokeTargetPin(scope, pin.ID); err != nil {
		t.Fatal(err)
	}
	// A pending request is not a decision. A scope label cannot give it a
	// different owner, even if the second program has the same revision number.
	openTargetRow(t, f.pg, scope, "pending.example")
	other := saveReviewedPolicy(t, f, f.other, "Scope: Other")
	f.expect(t, 200, "POST", policyPath(f.other, policySuffix(other.PolicyVersionID))+"/approve", policyApproveBody)
	f.exec(t, "INSERT INTO public.task_scope(task_id,kind,company_id,source) VALUES ($1,'company',$2,'agent')", task, f.other)
	f.expect(t, 200, "POST", path+"/revoke", policyRevokeBody)
	before := accessHistory(t, f, f.company, "")
	rows := before.Events
	if len(rows) != 5 || rows[0].Reason != "policy_revoked" || rows[4].Reason != "policy_approved" {
		t.Fatalf("expected approval, three target decisions and revocation, got %d events", len(rows))
	}
	for i, want := range []struct {
		id                      int64
		outcome, source, reason string
	}{
		{request, "revoked", "operator", "operator_revoked"},
		{denial, "denied", "target_gate", "rule_blocked"},
		{request, "allowed", "operator", "operator_approved"},
	} {
		got := rows[i+1]
		if got.PolicyVersionID != v.PolicyVersionID || got.Revision != 1 || got.TaskID != task ||
			len(got.TargetRef) != 16 || got.TargetRef != rows[1].TargetRef ||
			got.Action != "target" || got.RequestID != want.id || got.Outcome != want.outcome ||
			got.Source != want.source || got.Reason != want.reason {
			t.Fatalf("wrong historical attribution for %s", want.outcome)
		}
	}
	// Like archive cleanup, remove the transient requests. Restart both the
	// database connection and the server with a fresh operator session.
	f.exec(t, "DELETE FROM public.intercept_pending WHERE task_id=$1", strconv.FormatInt(task, 10))
	if err := f.pg.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := db.Open(f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	f.pg = reopened
	f.s = &Server{m: &Manager{pg: reopened}, jwtKey: []byte("new-key-for-restarted-local-test"), loginLimit: newLoginLimiter(time.Now)}
	f.h = f.s.Handler()
	f.token = f.login(t, artexUsername)
	if !reflect.DeepEqual(before, accessHistory(t, f, f.company, "")) {
		t.Fatal("restart changed historical access decisions")
	}
	if b := accessHistory(t, f, f.other, "").Events; len(b) != 1 || b[0].PolicyVersionID != other.PolicyVersionID {
		t.Fatal("scope labels mixed programs")
	}
	if !errors.Is(reopened.CheckTaskPolicy(t.Context(), task), db.ErrTaskPolicy) {
		t.Fatal("reading historical decisions restored revoked authority")
	}
}

func TestProgramAccessHistoryPaging(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	v := createTestHTTPPolicy(t, f)
	f.expect(t, 200, "POST", policyPath(f.company, policySuffix(v.PolicyVersionID))+"/approve", policyApproveBody)
	task := policyTask(t, f, f.company, v.PolicyVersionID)
	// Equal timestamps exercise the secondary key. Labels, free text and
	// result payloads must not be interpreted as reasons or authorizations.
	f.exec(t, `INSERT INTO public.intercept_pending
		(task_id, tool_name, status, decided_by, decided_at, reason, audit)
		SELECT $1, 'private-fixture', 'denied', 'model', now(), 'private-fixture',
			   '{"decision_reason":"private-fixture","output":"private-fixture"}'
		FROM generate_series(1,51)`, strconv.FormatInt(task, 10))
	first := accessHistory(t, f, f.company, "")
	if len(first.Events) != 50 || first.NextBefore != first.Events[49].ID {
		t.Fatal("expected a bounded page with a continuation")
	}
	query := "?before=" + strconv.FormatInt(first.NextBefore, 10)
	f.expect(t, 404, "GET", policyPath(f.other, "/access-history")+query, "")
	for _, bad := range []string{"?before=0", "?before=-2", "?before=1&before=2", "?company_id=1", "?before=1&other=2"} {
		f.expect(t, 400, "GET", policyPath(f.company, "/access-history")+bad, "")
	}
	// A more recent decision must not shift the boundary or relabel old rows.
	next := saveReviewedPolicy(t, f, f.company, "Scope: New")
	f.expect(t, 200, "POST", policyPath(f.company, policySuffix(next.PolicyVersionID))+"/approve", policyApproveBody)
	last := accessHistory(t, f, f.company, query)
	if len(last.Events) != 2 || last.NextBefore != 0 || last.Events[1].Reason != "policy_approved" {
		t.Fatal("incorrect continuation after a new revision")
	}
	var previous int64
	for _, event := range append(first.Events, last.Events[0]) {
		if event.Source != "model" || event.Action != "tool" || event.Outcome != "denied" || event.Reason != "model_review" ||
			event.TaskID != task || event.Revision != 1 || event.RequestID <= 0 || previous != 0 && previous <= event.ID {
			t.Fatal("lost, duplicate or misattributed decision")
		}
		previous = event.ID
	}
	if !errors.Is(f.pg.CheckTaskPolicy(t.Context(), task), db.ErrTaskPolicy) {
		t.Fatal("history of a superseded revision still authorized a task")
	}
}

func TestProgramAccessHistoryPolicyVeto(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	v := createTestHTTPPolicy(t, f)
	path := policyPath(f.company, policySuffix(v.PolicyVersionID))
	f.expect(t, 200, "POST", path+"/approve", `{"expected_status":"draft","reason":"Scope and exclusions confirmed"}`)
	task := policyTask(t, f, f.company, v.PolicyVersionID)
	if err := f.pg.CheckTaskPolicy(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	if err := f.pg.CheckTaskDispatch(t.Context(), task, true); err == nil {
		t.Fatal("a detached grant was accepted")
	}
	f.expect(t, 200, "POST", path+"/revoke", `{"expected_status":"approved","reason":"Program rules changed"}`)
	if !errors.Is(f.pg.CheckTaskPolicy(t.Context(), task), db.ErrTaskPolicy) {
		t.Fatal("a revoked task was accepted")
	}
	events := accessHistory(t, f, f.company, "").Events
	if len(events) != 4 || events[0].Reason != "policy_inactive" || events[1].Reason != "rules_changed" ||
		events[2].Reason != "live_check_required" || events[3].Reason != "scope_confirmed" {
		t.Fatalf("want two decisions and two vetoes with their causes, got %+v", events)
	}
	for _, i := range []int{0, 2} {
		if e := events[i]; e.Action != "policy" || e.Source != "system" || e.Outcome != "denied" ||
			e.TaskID != task || e.PolicyVersionID != v.PolicyVersionID {
			t.Fatal("a system refusal was attributed to the wrong authority")
		}
	}
}
