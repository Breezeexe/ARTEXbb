package codexaccount

import (
	"context"
	"fmt"
	"strings"
	"testing"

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
