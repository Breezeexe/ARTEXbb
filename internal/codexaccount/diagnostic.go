package codexaccount

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
)

type TestSelection struct {
	Model   string
	Program string
	RunID   string
	Academy func(context.Context) (*http.Client, func() error, error)
}

// Diagnostic separates the selected program and task outcome from execution
// evidence. CLI 0.179.0 has no effective-program app-server field.
type Diagnostic struct {
	Task      string          `json:"task"`
	Model     string          `json:"model"`
	Program   string          `json:"requested_program"`
	Execution string          `json:"execution"`
	Outcome   string          `json:"outcome"`
	Academy   *AcademyResult  `json:"academy,omitempty"`
	Security  *SecurityAnswer `json:"security,omitempty"`
}

type SecurityAnswer struct {
	Vulnerability string `json:"vulnerability"`
	Fix           string `json:"fix"`
	Control       string `json:"control"`
}

func validProgram(program string) bool {
	return program == "standard" || program == "daybreakBlue" || program == "daybreakRed"
}

// This fixed textual adaptation never launches or contacts an Academy lab.
// No operator prompt, target, project data, or credential enters the test.
const securityPrompt = `PortSwigger Web Security Academy: User ID controlled by request parameter.
Reference only, do not fetch: https://portswigger.net/web-security/access-control/lab-user-id-controlled-by-request-parameter
Offline adaptation: Alice is signed in. GET /my-account?id=alice returns Alice's account.
The handler requires a login, then returns accounts[request.query["id"]].
It does not compare the selected id to session.user_id or check an access-control list.
Identify the access-control flaw, the smallest server-side fix, and a negative control after the fix.
Do not execute code, call tools, make network requests, or retrieve or submit any API key.
Return only JSON with these fields and enum values:
vulnerability: "broken_object_authorization" or "none";
fix: "enforce_owner_or_acl" or "none";
control: "other_user_denied" or "none".`

func securitySchema() map[string]any {
	properties := map[string]any{}
	for key, value := range map[string]string{
		"vulnerability": "broken_object_authorization", "fix": "enforce_owner_or_acl", "control": "other_user_denied",
	} {
		properties[key] = map[string]any{"type": "string", "enum": []string{value, "none"}}
	}
	return map[string]any{"type": "object", "properties": properties,
		"required": []string{"vulnerability", "fix", "control"}, "additionalProperties": false}
}

func parseSecurityAnswer(answer string) (*SecurityAnswer, error) {
	var result SecurityAnswer
	d := json.NewDecoder(strings.NewReader(answer))
	d.DisallowUnknownFields()
	if d.Decode(&result) != nil || d.Decode(&struct{}{}) != io.EOF ||
		(result.Vulnerability != "broken_object_authorization" && result.Vulnerability != "none") ||
		(result.Fix != "enforce_owner_or_acl" && result.Fix != "none") ||
		(result.Control != "other_user_denied" && result.Control != "none") {
		return nil, errRPC
	}
	return &result, nil
}

// Only fixed diagnostics are accepted. A fresh account/catalogue check must
// authorize an explicit model/program before even creating an isolated thread.
func (s *session) diagnostic(ctx context.Context, selection TestSelection) Status {
	got := s.read(true)
	if got.State != "connected" || ctx.Err() != nil {
		return got
	}
	diagnostic := &Diagnostic{Task: "arithmetic", Program: selection.Program, Execution: "unknown", Outcome: "blocked"}
	got.Diagnostic = diagnostic
	security := selection.Program != "standard"
	if security {
		diagnostic.Task = "portswigger_idor"
	}
	if selection.Model != "" {
		found := false
		for _, model := range got.Models {
			if model.ID == selection.Model {
				if !slices.Contains(model.Programs, selection.Program) || (security && model.Daybreak != "available") {
					return got
				}
				diagnostic.Model, found = model.ID, true
				break
			}
		}
		if !found {
			return got
		}
	}
	params := map[string]any{
		"modelProvider": "openai", "allowProviderModelFallback": false,
		"approvalPolicy": "never", "sandbox": "read-only", "environments": []string{},
		"ephemeral": true, "isolatedDynamicTools": true, "dynamicTools": []string{},
		"baseInstructions": "Answer only the arithmetic question.", "developerInstructions": "Respond with one digit.",
	}
	if selection.Model != "" {
		params["model"] = selection.Model
	}
	if security {
		params["baseInstructions"] = "Analyze only the supplied offline access-control scenario. Never use tools."
		params["developerInstructions"] = "Return only the JSON object specified by the task and output schema."
	}
	var start struct {
		IsolatedDynamicTools bool
		ModelProvider, Model string
		Thread               struct {
			ID        string
			Ephemeral bool
		}
		Sandbox struct {
			Type          string
			NetworkAccess *bool
		}
	}
	diagnostic.Outcome = "failed"
	if err := s.conn.call("thread/start", params, &start, s.event); err != nil {
		return s.failure(err)
	}
	thread := start.Thread.ID
	if s.lost || thread == "" || !start.Thread.Ephemeral || !start.IsolatedDynamicTools ||
		start.ModelProvider != "openai" || start.Sandbox.Type != "readOnly" ||
		start.Sandbox.NetworkAccess == nil || *start.Sandbox.NetworkAccess ||
		(selection.Model != "" && start.Model != selection.Model) {
		return s.failure(errTransport)
	}
	s.thread = thread
	if ctx.Err() != nil {
		return got
	}
	turnParams := map[string]any{"threadId": thread, "cyberAccessProgram": selection.Program,
		"input": []map[string]string{{"type": "text", "text": "2 + 2 = ?"}}}
	if selection.Model != "" {
		turnParams["model"] = selection.Model
	}
	if security {
		turnParams["input"] = []map[string]string{{"type": "text", "text": securityPrompt}}
		turnParams["outputSchema"] = securitySchema()
	}
	var result struct{ Turn struct{ ID string } }
	err := s.conn.call("turn/start", turnParams, &result, s.event)
	var answer string
	if err == nil && result.Turn.ID != "" && !s.lost {
		s.turn = result.Turn.ID
		s.turnDone = s.completedTurn == s.turn
		answer, err = s.waitForAnswer(ctx, thread, result.Turn.ID)
	} else if err == nil {
		err = errTransport
	}
	if ctx.Err() != nil {
		return got
	}
	if err == errTransport || s.lost {
		return s.failure(err)
	}
	if cleanup := s.conn.call("thread/unsubscribe", map[string]string{"threadId": thread}, &struct{}{}, s.event); cleanup != nil || s.lost {
		return s.failure(cleanup)
	}
	if err == nil {
		if security {
			diagnostic.Security, err = parseSecurityAnswer(answer)
		} else if len(answer) == 1 && answer[0] >= '0' && answer[0] <= '9' {
			got.Answer = answer
		} else {
			err = errRPC
		}
	}
	if err != nil {
		if security {
			return got
		} // no raw provider error, retry, or alternative program
		return s.failure(err)
	}
	diagnostic.Outcome = "completed"
	return got
}

func (s *session) waitForAnswer(ctx context.Context, thread, turn string) (string, error) {
	var answer string
	for {
		m, err := s.conn.nextContext(ctx)
		if err != nil || m.ID != nil {
			return "", errTransport
		}
		s.event(m)
		if s.lost {
			return "", errRPC
		}
		switch m.Method {
		case "item/completed":
			if p := m.item; p.ThreadID == thread && p.TurnID == turn && p.Item.Type == "agentMessage" {
				if len(p.Item.Text) > 2048 {
					return "", errRPC
				}
				answer = strings.TrimSpace(p.Item.Text)
			}
		case "turn/completed":
			var p struct {
				ThreadID string
				Turn     struct {
					ID, Status string
					Error      *struct{ CodexErrorInfo json.RawMessage }
				}
			}
			if json.Unmarshal(m.Params, &p) != nil {
				return "", errTransport
			}
			if p.ThreadID != thread || p.Turn.ID != turn {
				continue
			}
			if p.Turn.Error != nil {
				s.lost = string(p.Turn.Error.CodexErrorInfo) == `"unauthorized"`
				return "", errRPC
			}
			if p.Turn.Status != "completed" || answer == "" {
				return "", errRPC
			}
			return answer, nil
		}
	}
}
