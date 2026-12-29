package db

import (
	"encoding/json"

	"github.com/Autumn-27/artex/internal/outputguard"
)

// RedactForDisplay operates on an output copy only. Never change the inputs
// used to evaluate a pending decision or the original historical record.
func (p *InterceptPending) RedactForDisplay() {
	if outputguard.PrivateActivity(p.ToolName, "") {
		p.ToolInput = json.RawMessage(`{"redacted":true}`)
	} else {
		p.ToolInput = publicRecord(p.ToolInput)
	}
	p.Reason = outputguard.Redact(p.Reason)
}

// PrivateInput indicates that the operator cannot review the original request.
func (p InterceptPending) PrivateInput() bool {
	return outputguard.PrivateActivity(p.ToolName, string(p.ToolInput))
}

// Keep unaffected fields as raw JSON (notably int64 identifiers). Drop
// private subtrees in full; rewriting text inside a signed request or a
// structured argument can give it a different meaning.
func publicRecord(raw json.RawMessage) json.RawMessage {
	if !outputguard.SensitiveRecord(string(raw)) {
		return raw
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return json.RawMessage(`{}`)
	}
	for key, value := range fields {
		field, err := json.Marshal(map[string]json.RawMessage{key: value})
		if err != nil || outputguard.SensitiveRecord(string(field)) {
			delete(fields, key)
		}
	}
	clean, err := json.Marshal(fields)
	if err != nil || outputguard.SensitiveRecord(string(clean)) {
		return json.RawMessage(`{}`)
	}
	return clean
}

func (r *InterceptApprovalRow) RedactForDisplay() {
	r.InterceptPending.RedactForDisplay()
	r.ConvTitle = outputguard.Redact(r.ConvTitle)
	r.RuleName = outputguard.Redact(r.RuleName)
}

func (d *InterceptDetail) RedactForDisplay() {
	d.InterceptApprovalRow.RedactForDisplay()
	if d.Audit != nil {
		raw, err := json.Marshal(d.Audit)
		if err != nil || outputguard.PrivateActivity(d.ToolName, string(raw)) {
			d.Audit = d.Audit.publicDecision()
		}
	}
}

// Retain the identity of the decision, its target and its link to history.
// Omit untrusted context, model input and tool output from a private audit.
func (a *InterceptAudit) publicDecision() *InterceptAudit {
	out := *a
	out.UserMessage, out.Context, out.ModelInput, out.JudgeAnswers, out.Output = "", nil, nil, nil, ""
	out.InitialReason = outputguard.Redact(a.InitialReason)
	out.DecisionReason = outputguard.Redact(a.DecisionReason)
	out.RuleName = outputguard.Redact(a.RuleName)
	out.Approver = outputguard.Redact(a.Approver)
	return &out
}
