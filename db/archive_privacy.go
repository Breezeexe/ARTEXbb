package db

import (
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
