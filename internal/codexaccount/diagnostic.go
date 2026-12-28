package codexaccount

import (
	"context"
	"encoding/json"
	"strings"
)

// This is an account connectivity check, not a chat endpoint. Neither caller
// text nor project data is accepted. Require the host to confirm tool isolation
// before sending even the fixed arithmetic question.
func (s *session) diagnostic(ctx context.Context) Status {
	got := s.read(true)
	if got.State != "connected" || ctx.Err() != nil {
		return got
	}
	var start struct {
		IsolatedDynamicTools bool
		ModelProvider        string
		Thread               struct {
			ID        string
			Ephemeral bool
		}
		Sandbox struct {
			Type          string
			NetworkAccess *bool
		}
	}
	err := s.conn.call("thread/start", map[string]any{
		"modelProvider": "openai", "allowProviderModelFallback": false,
		"approvalPolicy": "never", "sandbox": "read-only", "environments": []string{},
		"ephemeral": true, "isolatedDynamicTools": true, "dynamicTools": []string{},
		"baseInstructions":      "Answer only the arithmetic question.",
		"developerInstructions": "Respond with one digit.",
	}, &start, s.event)
	if err != nil {
		return s.failure(err)
	}
	thread := start.Thread.ID
	if s.lost || thread == "" || !start.Thread.Ephemeral || !start.IsolatedDynamicTools ||
		start.ModelProvider != "openai" || start.Sandbox.Type != "readOnly" ||
		start.Sandbox.NetworkAccess == nil || *start.Sandbox.NetworkAccess {
		return s.failure(errTransport)
	}
	var result struct{ Turn struct{ ID string } }
	if ctx.Err() != nil {
		return s.failure(errTransport)
	}
	err = s.conn.call("turn/start", map[string]any{
		"threadId": thread, "cyberAccessProgram": "standard",
		"input": []map[string]string{{"type": "text", "text": "2 + 2 = ?"}},
	}, &result, s.event)
	if err == nil && result.Turn.ID != "" && !s.lost {
		got.Answer, err = s.waitForAnswer(thread, result.Turn.ID)
	} else if err == nil {
		err = errTransport
	}
	if err == errTransport || s.lost {
		return s.failure(err)
	}
	if cleanup := s.conn.call("thread/unsubscribe", map[string]string{"threadId": thread}, &struct{}{}, s.event); cleanup != nil || s.lost {
		return s.failure(cleanup)
	}
	if err != nil {
		return s.failure(err)
	}
	return got
}

func (s *session) waitForAnswer(thread, turn string) (string, error) {
	var answer string
	for s.conn.input.Scan() {
		var m message
		if json.Unmarshal(s.conn.input.Bytes(), &m) != nil || m.ID != nil {
			return "", errTransport
		}
		s.event(m)
		if s.lost {
			return "", errRPC
		}
		switch m.Method {
		case "item/started", "item/completed":
			var p struct {
				ThreadID, TurnID string
				Item             struct{ Type, Text string }
			}
			if json.Unmarshal(m.Params, &p) != nil {
				return "", errTransport
			}
			if p.ThreadID != thread || p.TurnID != turn {
				continue
			}
			switch p.Item.Type {
			case "userMessage", "reasoning":
			case "agentMessage":
				if m.Method == "item/completed" {
					answer = strings.TrimSpace(p.Item.Text)
				}
			default:
				// Dynamic-only isolation with an empty tool list must not
				// produce tool traffic, even without an approval request.
				return "", errTransport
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
			// Never reflect arbitrary model output, IDs or provider errors.
			if p.Turn.Status != "completed" || len(answer) != 1 || answer[0] < '0' || answer[0] > '9' {
				return "", errRPC
			}
			return answer, nil
		}
	}
	return "", errTransport
}
