package db

import (
	"bytes"
	"encoding/json"

	"github.com/Autumn-27/artex/internal/outputguard"
)

// Apply the same restrictions to historical rows as to the diagnostic API.
// Keep the original JSON for unaffected rows. If a replacement is necessary,
// leave unrelated columns (including large IDs) as raw JSON, never float64.
// Work one row at a time for both embedded and streaming archives.
func readArchiveRow(row interface{ Scan(...any) error }, table string) ([]byte, error) {
	var raw []byte
	if err := row.Scan(&raw); err != nil {
		return nil, err
	}
	var changes map[string]any
	switch table {
	case "intercept_pending":
		var row struct {
			InterceptPending
			Audit json.RawMessage `json:"audit"`
		}
		if err := json.Unmarshal(raw, &row); err != nil {
			return nil, err
		}
		original := row.InterceptPending
		row.RedactForDisplay()
		if row.Reason != original.Reason || !bytes.Equal(row.ToolInput, original.ToolInput) {
			changes = map[string]any{"tool_input": row.ToolInput, "reason": row.Reason}
		}
		if len(row.Audit) != 0 && string(row.Audit) != "null" && outputguard.PrivateActivity(row.ToolName, string(row.Audit)) {
			var audit InterceptAudit
			if err := json.Unmarshal(row.Audit, &audit); err != nil {
				return nil, err
			}
			if changes == nil {
				changes = make(map[string]any)
			}
			changes["audit"] = audit.publicDecision()
		}
	case "side_question_sessions":
		var session struct{ Snapshot, Memory json.RawMessage }
		if err := json.Unmarshal(raw, &session); err != nil {
			return nil, err
		}
		snapshot, memory := publicSideSnapshot(session.Snapshot), publicRecord(session.Memory)
		if !bytes.Equal(snapshot, session.Snapshot) || !bytes.Equal(memory, session.Memory) {
			changes = map[string]any{"snapshot": snapshot, "memory": memory}
		}
	case "side_question_requests":
		var q struct{ Question, Answer, Error string }
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, err
		}
		question, answer, diagnostic := outputguard.Redact(q.Question), outputguard.Redact(q.Answer), sanitizeSideError(q.Error)
		if question != q.Question || answer != q.Answer || diagnostic != q.Error {
			changes = map[string]any{"question": question, "answer": answer, "error": diagnostic}
		}
	case "activity":
		var a Activity
		// Detail is intentionally excluded from the public Activity JSON shape.
		view := struct {
			*Activity
			Detail string `json:"detail"`
		}{Activity: &a}
		if err := json.Unmarshal(raw, &view); err != nil {
			return nil, err
		}
		summary := outputguard.ActivityText(a.Tool, a.Summary)
		detail := outputguard.ActivityText(a.Tool, view.Detail)
		if summary != a.Summary || detail != view.Detail || outputguard.PrivateActivity(a.Tool, string(a.Metadata)) {
			changes = map[string]any{"summary": summary, "detail": detail, "metadata": nil}
		}
	case "llm_records":
		var r LLMRecord
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		if r.protectBodies() {
			changes = map[string]any{"request_body": "", "response_body": "", "raw_request": "", "raw_response": "", "error": r.Error}
		}
	case "findings":
		var f struct {
			Report string `json:"report"`
		}
		if err := json.Unmarshal(raw, &f); err != nil {
			return nil, err
		}
		if text := outputguard.Redact(f.Report); text != f.Report {
			changes = map[string]any{"report": text}
		}
	}
	if len(changes) == 0 {
		return raw, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	for key, value := range changes {
		if _, present := fields[key]; !present {
			continue
		}
		data, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		fields[key] = data
	}
	return json.Marshal(fields)
}

// Old results can be unlabelled. A checkpoint request is an opaque replay
// unit: omit it if the history contains a credential listing, not just
// because the tool appears in the available schema. Keep ownership/version.
func publicSideSnapshot(raw json.RawMessage) json.RawMessage {
	clean := publicRecord(raw)
	if !bytes.Contains(clean, []byte(`"list_task_credentials"`)) {
		return clean
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(clean, &fields) != nil {
		return json.RawMessage(`{}`)
	}
	var request struct{ Messages json.RawMessage }
	if json.Unmarshal(fields["request"], &request) == nil &&
		!bytes.Contains(request.Messages, []byte(`"list_task_credentials"`)) {
		return clean
	}
	delete(fields, "request")
	out, err := json.Marshal(fields)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return out
}
