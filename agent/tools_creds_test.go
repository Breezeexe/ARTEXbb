package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

func TestListTaskCredentialsReturnsOperatorMetadataOnly(t *testing.T) {
	d, ts, taskID := impactFixture(t)
	ensureTestSecrets(t, d)
	for _, in := range []db.TaskCredentialInput{
		{Domain: "fixture.test", Username: "operator", Source: "user", Password: "fixture-secret", Note: "fixture-secret-in-note"},
		{Domain: "fixture.test", Username: "empty", Source: "user"},
		{Domain: "fixture.test", Username: "historical", Source: "agent", Password: "history-fixture-secret"},
	} {
		if _, err := ts.UpsertTaskCredential(taskID, in); err != nil {
			t.Fatal(err)
		}
	}

	// Leave taskID unset on the ToolSet to exercise its exploration-scoped fallback.
	tools := NewToolSet(ts, "worker")
	tool := tools.listTaskCredentials()
	input := json.RawMessage(`{}`)
	if !tool.IsReadOnly(input) {
		t.Fatal("account metadata tool must be read-only")
	}
	result, err := tool.Call(t.Context(), input, nil)
	if err != nil || result.IsError || len(result.Content) != 1 {
		t.Fatalf("expected one metadata result: err=%v error=%v blocks=%d", err, result.IsError, len(result.Content))
	}
	var out struct {
		Credentials []map[string]any `json:"credentials"`
	}
	if err := json.Unmarshal([]byte(result.Content[0].Text), &out); err != nil {
		t.Fatal("credential tool result is not valid JSON")
	}
	want := []string{"operator", "empty"}
	if len(out.Credentials) != len(want) {
		t.Fatalf("got %d metadata rows, want %d", len(out.Credentials), len(want))
	}
	for i, c := range out.Credentials {
		id, ok := c["id"].(float64)
		if len(c) != 4 || !ok || id <= 0 ||
			c["domain"] != "fixture.test" || c["username"] != want[i] || c["source"] != "user" {
			t.Fatalf("row %d does not contain only expected operator metadata", i)
		}
	}
	stored, err := d.TaskCredentials(taskID)
	if err != nil || len(stored) != 3 || stored[2].Source != "agent" {
		t.Fatal("historical account was not retained in storage")
	}
}

func TestHistoricalCredentialTraceRedactsModelReadsOnly(t *testing.T) {
	_, ts, _ := impactFixture(t)
	intentID, err := ts.AddIntent(map[string]any{"summary": "local fixture"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	const secret = "WP08_TRACE_SENTINEL"
	rows := []db.Activity{
		{Kind: "tool_use", Tool: "save_task_credential", Summary: secret, Detail: `{"password":"` + secret + `"}`},
		{Kind: "tool_result", Tool: "list_task_credentials", Summary: secret, Detail: secret},
		{Kind: "tool_result", Tool: "graph_overview", Summary: secret, Detail: `{"task_credentials":[{"token":"` + secret},
		{Kind: "tool_result", Tool: "fixture", Summary: "neighbor summary", Detail: "neighbor detail"},
	}
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		row.NodeID = &intentID
		id, err := ts.AppendActivity(row)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	tools := NewToolSet(ts, "fixture")
	steps := callReadJSON(t, tools.getWorkerTrace(), fmt.Sprintf(`{"intent_id":%d}`, intentID))
	stepIDs, err := json.Marshal(ids)
	if err != nil {
		t.Fatal(err)
	}
	details := callReadJSON(t, tools.getWorkerTrace(), fmt.Sprintf(`{"intent_id":%d,"step_ids":%s}`, intentID, stepIDs))
	for _, check := range []struct {
		view any
		keep string
	}{{steps, "neighbor summary"}, {details, "neighbor detail"}} {
		wire, err := json.Marshal(check.view)
		if err != nil {
			t.Fatal(err)
		}
		text := string(wire)
		if strings.Contains(text, secret) || !strings.Contains(text, check.keep) ||
			strings.Count(text, "Historical credential activity omitted.") != 3 {
			t.Fatal("model trace does not preserve unrelated data and omit credential activity")
		}
	}
	for _, search := range []struct {
		hitKey string
		result any
	}{
		{"steps", callReadJSON(t, tools.getWorkerTrace(), fmt.Sprintf(`{"intent_id":%d,"q":%q}`, intentID, secret))},
		{"hits", callReadJSON(t, tools.searchAllWorkerTraces(), fmt.Sprintf(`{"q":%q,"include_detail":true}`, secret))},
	} {
		if hits := search.result.(map[string]any)[search.hitKey].([]any); len(hits) != 0 {
			t.Fatal("keyword search reveals a credential activity match")
		}
	}
	raw, err := ts.ActivityByIDsWithSources(ids)
	if err != nil || len(raw) != len(rows) {
		t.Fatalf("load original activity: rows=%d err=%v", len(raw), err)
	}
	summaries, err := ts.ActivityTrace(intentID, len(rows))
	if err != nil || len(summaries) != len(rows) {
		t.Fatalf("load original summaries: rows=%d err=%v", len(summaries), err)
	}
	for i, row := range rows {
		if summaries[i].ID != ids[i] || summaries[i].Summary != row.Summary || raw[i].ID != ids[i] || raw[i].Detail != row.Detail {
			t.Errorf("stored step %d changed", i)
		}
	}
}

func TestRetiredTaskCredentialWriteToolAbsent(t *testing.T) {
	const retired = "save_task_credential"
	for _, seed := range BuiltinToolSeeds() {
		if seed.Key == retired {
			t.Error("removed write tool is still seeded")
		}
	}
	for _, tool := range NewToolSet(nil, "worker").WorkerTools() {
		if tool.Name() == retired {
			t.Error("removed write tool is still callable by the worker")
		}
	}
}
