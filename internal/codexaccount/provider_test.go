package codexaccount

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
)

func TestAccountProviderChatAndHostToolCalls(t *testing.T) {
	for _, tool := range []bool{false, true} {
		t.Run(fmt.Sprint(tool), func(t *testing.T) {
			answer := `{"text":"hello","tool_calls":[]}`
			if tool {
				answer = `{"text":"","tool_calls":[{"id":"call-1","name":"read_document","arguments":"{\"id\":7}"}]}`
			}
			p := replay(login + connected + `{"id":4,"result":{"data":[{"model":"account-model","availableAccessPrograms":{"cyber":["standard","daybreakBlue"],"daybreakAvailability":"available"}}]}}` + "\n" +
				`{"id":5,"result":{"account":{"type":"chatgpt","email":"private@example.invalid"},"userId":"private-id"}}` + "\n" +
				`{"id":6,"result":{"data":[{"model":"account-model","availableAccessPrograms":{"cyber":["standard","daybreakBlue"],"daybreakAvailability":"available"}}]}}` + "\n" +
				`{"id":7,"result":{"model":"account-model","modelProvider":"openai","isolatedDynamicTools":true,"thread":{"id":"thread","ephemeral":true},"sandbox":{"type":"readOnly","networkAccess":false}}}` + "\n" +
				`{"id":8,"result":{"turn":{"id":"turn"}}}` + "\n" +
				fmt.Sprintf(`{"method":"item/completed","params":{"threadId":"thread","turnId":"turn","item":{"type":"agentMessage","text":%q}}}`, answer) + "\n" +
				`{"method":"turn/completed","params":{"threadId":"thread","turn":{"id":"turn","status":"completed"}}}` + "\n" +
				`{"id":9,"result":{}}` + "\n")
			s := service(t, p)
			status, _ := s.Do(context.Background(), operator, "login", "", TestSelection{})
			status, _ = s.Do(context.Background(), operator, "account", status.Revision, TestSelection{})
			provider, err := s.Provider(operator, status.Revision, "account-model", "daybreakBlue")
			if err != nil {
				t.Fatal(err)
			}
			req := llm.CompletionRequest{System: []string{"Host instructions"}, Messages: []llm.Message{llm.UserText("hello")}}
			if tool {
				req.Tools = []llm.ToolSchema{{Name: "read_document", InputSchema: map[string]any{"type": "object"}}}
			}
			reply, stop, _, err := provider.Complete(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			if tool {
				if stop != "tool_use" || len(reply.ToolUses()) != 1 || string(reply.ToolUses()[0].Input) != `{"id":7}` {
					t.Fatalf("bad tool reply: %+v %s", reply, stop)
				}
			} else if reply.Text() != "hello" || stop != "end_turn" {
				t.Fatalf("bad chat reply: %+v %s", reply, stop)
			}
			sent := p.sent.String()
			for _, required := range []string{`"model":"account-model"`, `"cyberAccessProgram":"daybreakBlue"`, `"allowProviderModelFallback":false`, `"dynamicTools":[]`, `"isolatedDynamicTools":true`, `"outputSchema":`} {
				if !strings.Contains(sent, required) {
					t.Errorf("missing contract %s", required)
				}
			}
		})
	}
}

func TestAccountProviderRejectsUnconnectedOrUnlistedSelection(t *testing.T) {
	s := &Service{}
	if _, err := s.Provider(operator, "old", "account-model", "standard"); err == nil {
		t.Fatal("signed-out account accepted")
	}
	s.owner = 7
	s.state = "connected"
	s.revision = "revision"
	for _, program := range []string{"standard", "daybreakBlue", "daybreak", "other"} {
		if _, err := s.Provider(operator, "revision", "unlisted", program); err == nil {
			t.Fatal("unlisted model accepted")
		}
	}
}

func TestAccountProviderRechecksExpiryBeforeSendingTurn(t *testing.T) {
	stream := replay(`{"id":0,"result":{"account":null}}` + "\n")
	s := &Service{owner: 7, session: session{conn: newRPC(stream), state: "connected", revision: "account", identity: identity{UserID: "id"}, models: []Model{{ID: "model", Programs: []string{"standard"}}}}}
	defer s.Close()
	p, err := s.Provider(operator, "account", "model", "standard")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := p.Complete(t.Context(), llm.CompletionRequest{Messages: []llm.Message{llm.UserText("hello")}}); err == nil {
		t.Fatal("expired account answered")
	}
	if strings.Contains(stream.sent.String(), "thread/start") || strings.Contains(stream.sent.String(), "turn/start") {
		t.Fatal("expired account sent a turn")
	}
}

func TestAccountProviderLogoutInterruptsInFlightAndQueuedCancellation(t *testing.T) {
	client, server := net.Pipe()
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	defer server.Close()
	go func() {
		decoder := json.NewDecoder(server)
		encoder := json.NewEncoder(server)
		for {
			var m struct {
				ID     int
				Method string
			}
			if decoder.Decode(&m) != nil {
				return
			}
			var result any = map[string]any{}
			switch m.Method {
			case "account/read":
				result = map[string]any{"account": map[string]string{"type": "chatgpt"}, "userId": "id"}
			case "model/list":
				result = map[string]any{"data": []any{map[string]any{"model": "model", "availableAccessPrograms": map[string]any{"cyber": []string{"standard"}}}}}
			case "thread/start":
				result = map[string]any{"model": "model", "modelProvider": "openai", "isolatedDynamicTools": true, "thread": map[string]any{"id": "thread", "ephemeral": true}, "sandbox": map[string]any{"type": "readOnly", "networkAccess": false}}
			case "turn/start":
				if encoder.Encode(map[string]any{"id": m.ID, "result": map[string]any{"turn": map[string]string{"id": "turn"}}}) != nil {
					return
				}
				close(started)
				<-release
				return
			default:
				return
			}
			if encoder.Encode(map[string]any{"id": m.ID, "result": result}) != nil {
				return
			}
		}
	}()
	s := &Service{owner: 7, session: session{conn: newRPC(client), state: "connected", revision: "account", identity: identity{UserID: "id"}, models: []Model{{ID: "model", Programs: []string{"standard"}}}}}
	defer s.Close()
	p, err := s.Provider(operator, "account", "model", "standard")
	if err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() {
		message, _, _, err := p.Complete(context.Background(), llm.CompletionRequest{Messages: []llm.Message{llm.UserText("hello")}})
		if message.Text() != "" {
			finished <- fmt.Errorf("stale text")
			return
		}
		finished <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("turn did not start")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	queued := make(chan error, 1)
	go func() { _, _, _, err := p.Complete(ctx, llm.CompletionRequest{}); queued <- err }()
	select {
	case err := <-queued:
		if err == nil {
			t.Fatal("cancelled queued request succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("queued cancellation waits for active turn")
	}
	state, err := s.Do(t.Context(), operator, "logout", "account", TestSelection{})
	if err != nil || state.State != "signed_out" {
		t.Fatal("logout failed", err)
	}
	select {
	case err := <-finished:
		if err == nil {
			t.Fatal("stale completion succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("logout did not interrupt the turn")
	}
}

func TestAccountProviderRequiresExplicitDaybreakEntitlement(t *testing.T) {
	for _, access := range []string{"unknown", "unavailable"} {
		stream := replay("")
		s := &Service{owner: 7, session: session{conn: newRPC(stream), state: "connected", revision: "r", models: []Model{{ID: "model", Daybreak: access, Programs: []string{"standard", "daybreakBlue"}}}}}
		if _, err := s.Provider(operator, "r", "model", "daybreakBlue"); err == nil {
			t.Fatal("unconfirmed Daybreak accepted")
		}
		if stream.sent.Len() != 0 {
			t.Fatal("invalid entitlement sent a request")
		}
		s.Close()
	}
}

func TestAccountProviderNeverRunsAnOvertakenSelection(t *testing.T) {
	stream := replay("")
	s := &Service{owner: 7, session: session{conn: newRPC(stream), state: "connected", revision: "r", models: []Model{{ID: "first", Programs: []string{"standard"}}, {ID: "second", Programs: []string{"standard"}}}}}
	defer s.Close()
	first, err := s.Provider(operator, "r", "first", "standard")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Provider(operator, "r", "second", "standard"); err != nil {
		t.Fatal(err)
	}
	if first.(interface{ AccountReady() bool }).AccountReady() {
		t.Fatal("overtaken selection still reports ready")
	}
	if _, _, _, err := first.Complete(t.Context(), llm.CompletionRequest{Messages: []llm.Message{llm.UserText("late")}}); err == nil {
		t.Fatal("overtaken model request succeeded")
	}
	if stream.sent.Len() != 0 {
		t.Fatal("overtaken model was contacted")
	}
}
