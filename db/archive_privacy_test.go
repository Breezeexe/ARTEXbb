package db

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/sidequestion"
	"github.com/Autumn-27/norma/llm"
)

func TestTaskArchiveHistoricalPrivacy(t *testing.T) {
	d := policyTestDB(t, "archive_privacy")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(d.EnsureLLMRecordsTable())
	must(d.EnsureLLMUsageTable())
	task, err := d.CreateTask("local fixture", "archive controls", nil, 0, 0)
	must(err)
	const marker = "BB31_SYNTHETIC_419"
	const secret = "Authorization: Bearer " + marker
	const reason = "outside approved rules"
	now := time.Now().UTC()
	owner := strconv.FormatInt(task.ID, 10)
	approval, err := d.CreateDecidedIntercept(0, 0, owner, "fixture", "local",
		[]byte(`{"reference":"public record","note":"Authorization: Bearer BB31_SYNTHETIC_419"}`), "denied", reason,
		&InterceptAudit{CapturedAt: now, InitialAction: "deny", InitialReason: reason,
			Correlation: "exact", ToolUseID: "fixture-9", Approver: "operator",
			Targets:         []InterceptTarget{{Host: "fixture.invalid", PinID: 9}},
			ExecutionStatus: "not_executed", Output: secret})
	must(err)
	s := sidequestion.Snapshot{Parent: sidequestion.Parent{TaskID: task.ID, ExplorationID: task.ExplorationID},
		RunID: 1, Version: 1, CapturedAt: now,
		Request: llm.CompletionRequest{Messages: []llm.Message{llm.UserText(secret)}}}
	must(d.SaveSideSnapshot(t.Context(), s))
	e, _, err := d.StartSideRequest(t.Context(), s, "fixture", "public question")
	must(err)
	must(d.SaveSideMemory(t.Context(), *e, sidequestion.Memory{History: secret, Through: 1}))
	// Historical raw diagnostics predate any filtering of new writes.
	_, err = d.Exec("UPDATE side_question_requests SET status='failed',error=$1,answer=$2 WHERE id=$3",
		secret, "public prefix\n"+secret, e.ID)
	must(err)

	var stream bytes.Buffer
	embedded, err := d.SnapshotTaskArchive(task.ID)
	must(err)
	streamed, err := d.SnapshotTaskArchiveWithLLMRecords(task.ID, &stream)
	must(err)
	for name, snapshot := range map[string]*TaskArchiveSnapshot{"embedded": embedded, "streamed": streamed} {
		t.Run(name+"/intercept_pending", func(t *testing.T) {
			raw := snapshot.Tables["intercept_pending"]
			var rows []InterceptDetail
			if err := json.Unmarshal(raw, &rows); err != nil || len(rows) != 1 {
				t.Fatalf("approval history missing or invalid: %v", err)
			}
			row := rows[0]
			if row.ID != approval || row.TaskID == nil || *row.TaskID != owner || row.Status != "denied" ||
				row.Reason != reason || row.DecidedAt == nil || row.Audit == nil || row.Audit.InitialAction != "deny" ||
				row.Audit.InitialReason != reason || !row.Audit.CapturedAt.Equal(now) {
				t.Error("archive did not retain the denial audit")
			}
			if bytes.Contains(raw, []byte(marker)) {
				t.Error("synthetic authorization marker retained in approval archive")
			}
			if !bytes.Contains(row.ToolInput, []byte("public record")) || row.Audit == nil ||
				row.Audit.Correlation != "exact" || row.Audit.ToolUseID != "fixture-9" || row.Audit.Approver != "operator" ||
				len(row.Audit.Targets) != 1 || row.Audit.Targets[0].PinID != 9 {
				t.Error("lost public audit context or correlation")
			}
		})
		t.Run(name+"/side_question_sessions", func(t *testing.T) {
			raw := snapshot.Tables["side_question_sessions"]
			var rows []struct {
				Snapshot sidequestion.Snapshot
				Memory   sidequestion.Memory
			}
			if err := json.Unmarshal(raw, &rows); err != nil || len(rows) != 1 ||
				rows[0].Snapshot.Parent.TaskID != task.ID || rows[0].Memory.Through != 1 {
				t.Fatalf("lost checkpoint ownership or sequence: %v", err)
			}
			if bytes.Contains(raw, []byte(marker)) {
				t.Error("synthetic authorization marker retained in archived checkpoint")
			}
		})
		t.Run(name+"/side_question_requests", func(t *testing.T) {
			raw := snapshot.Tables["side_question_requests"]
			var rows []sidequestion.Exchange
			if err := json.Unmarshal(raw, &rows); err != nil || len(rows) != 1 {
				t.Fatalf("diagnostic history missing or invalid: %v", err)
			}
			row := rows[0]
			if row.ID != e.ID || row.Question != "public question" || row.Status != "failed" ||
				!strings.Contains(row.Answer, "public prefix") || row.Error == "" {
				t.Error("archive lost the public diagnostic")
			}
			if bytes.Contains(raw, []byte(marker)) {
				t.Error("synthetic authorization marker retained in side-question archive")
			}
		})
	}

	// Historical list results contain no recognizable header or field label.
	// A tool result is attributed by ID, not by its position in the batch.
	s.Version++
	s.Request.Messages = []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.BlockToolUse, Name: "list_task_credentials", ID: "private", Input: json.RawMessage(`{}`)},
			{Type: llm.BlockToolUse, Name: "fixture", ID: "public", Input: json.RawMessage(`{}`)},
		}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{
			llm.ToolResultText("public", "ordinary result", false),
			llm.ToolResultText("private", marker, false),
		}},
	}
	must(d.SaveSideSnapshot(t.Context(), s))
	embedded, err = d.SnapshotTaskArchive(task.ID)
	must(err)
	stream.Reset()
	streamed, err = d.SnapshotTaskArchiveWithLLMRecords(task.ID, &stream)
	must(err)
	for name, snapshot := range map[string]*TaskArchiveSnapshot{"embedded": embedded, "streamed": streamed} {
		t.Run(name+"/unlabelled_result", func(t *testing.T) {
			raw := snapshot.Tables["side_question_sessions"]
			var rows []struct{ Snapshot sidequestion.Snapshot }
			if err := json.Unmarshal(raw, &rows); err != nil || len(rows) != 1 ||
				rows[0].Snapshot.Parent.TaskID != task.ID || rows[0].Snapshot.Version != s.Version {
				t.Fatalf("lost checkpoint ownership or version: %v", err)
			}
			if bytes.Contains(raw, []byte(marker)) {
				t.Error("unlabelled synthetic marker retained in archived result")
			}
		})
	}
}
