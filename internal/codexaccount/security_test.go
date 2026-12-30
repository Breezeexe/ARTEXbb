package codexaccount

import (
	"encoding/json"
	"strings"
	"testing"
)

const cyberCatalog = `{"data":[{"model":"cyber","displayName":"Cyber","isDefault":true,"availableAccessPrograms":{"cyber":["standard","daybreakRed"],"daybreakAvailability":"available"}}]}`

const securityReady = login + connected + `{"id":4,"result":` + cyberCatalog + `}
{"id":5,"result":{"account":{"type":"chatgpt","email":"private@example.invalid"},"userId":"private-id"}}
{"id":6,"result":` + cyberCatalog + `}
`

const securityAnswer = `{"method":"item/completed","params":{"threadId":"thread","turnId":"turn","item":{"type":"agentMessage","text":"{\"vulnerability\":\"broken_object_authorization\",\"fix\":\"enforce_owner_or_acl\",\"control\":\"other_user_denied\"}"}}}
{"method":"turn/completed","params":{"threadId":"thread","turn":{"id":"turn","status":"completed"}}}
{"id":9,"result":{"status":"unsubscribed"}}
`

func TestDaybreakSecurityTestPinsSelectionWithoutClaimingExecution(t *testing.T) {
	p := replay(securityReady + strings.Replace(isolated, `"modelProvider":"openai"`, `"modelProvider":"openai","model":"cyber"`, 1) + turn + securityAnswer)
	s := service(t, p)
	s.Do(t.Context(), operator, "login", "", TestSelection{})
	status, _ := s.Do(t.Context(), operator, "account", "", TestSelection{})
	got, err := s.Do(t.Context(), operator, "test", status.Revision, TestSelection{Model: "cyber", Program: "daybreakRed"})
	b, _ := json.Marshal(got)
	var response struct {
		Diagnostic struct {
			Task, Model, Outcome, Execution string
			Program                         string `json:"requested_program"`
			Security                        struct{ Vulnerability, Fix, Control string }
		}
	}
	json.Unmarshal(b, &response)
	d := response.Diagnostic
	if err != nil || got.State != "connected" || d.Task != "portswigger_idor" || d.Model != "cyber" || d.Program != "daybreakRed" ||
		d.Outcome != "completed" || d.Execution != "unknown" || d.Security.Vulnerability != "broken_object_authorization" ||
		d.Security.Fix != "enforce_owner_or_acl" || d.Security.Control != "other_user_denied" {
		t.Fatalf("expected a bounded security answer with unconfirmed execution, got %s %v", b, err)
	}
	var started int
	for _, line := range strings.Split(strings.TrimSpace(p.sent.String()), "\n") {
		var rpc struct {
			Method string
			Params struct {
				Model, CyberAccessProgram  string
				AllowProviderModelFallback bool
			}
		}
		json.Unmarshal([]byte(line), &rpc)
		if rpc.Method == "thread/start" || rpc.Method == "turn/start" {
			started++
			if rpc.Params.Model != "cyber" || rpc.Params.AllowProviderModelFallback {
				t.Fatal("requested model was not pinned or fallback was enabled")
			}
		}
		if rpc.Method == "turn/start" && rpc.Params.CyberAccessProgram != "daybreakRed" {
			t.Fatal("selected Daybreak program was replaced")
		}
	}
	if started != 2 || !strings.Contains(p.sent.String(), "PortSwigger") || strings.Contains(p.sent.String(), "private") {
		t.Fatal("expected one isolated Academy task without account data or retries")
	}
}

func TestDaybreakNeverAcceptsReroutedModel(t *testing.T) {
	const rerouted = `{"method":"model/rerouted","params":{"threadId":"thread","turnId":"turn","fromModel":"cyber","toModel":"general","reason":"highRiskCyberActivity"}}
`
	p := replay(securityReady + strings.Replace(isolated, `"modelProvider":"openai"`, `"modelProvider":"openai","model":"cyber"`, 1) + turn + rerouted + securityAnswer)
	s := service(t, p)
	s.Do(t.Context(), operator, "login", "", TestSelection{})
	status, _ := s.Do(t.Context(), operator, "account", "", TestSelection{})
	got, err := s.Do(t.Context(), operator, "test", status.Revision, TestSelection{Model: "cyber", Program: "daybreakRed"})
	if err != nil || got.State != "unavailable" || got.Diagnostic != nil || !p.closed {
		t.Fatalf("accepted a response from another model: %+v %v", got, err)
	}
}

func TestDaybreakRevalidatesSelectionBeforeCreatingThread(t *testing.T) {
	for _, tc := range []struct{ name, catalog, model, program string }{
		{"revoked", strings.Replace(cyberCatalog, `"daybreakAvailability":"available"`, `"daybreakAvailability":"enrollmentRequired"`, 1), "cyber", "daybreakRed"},
		{"unknown", strings.Replace(cyberCatalog, `"daybreakAvailability":"available"`, `"daybreakAvailability":"default"`, 1), "cyber", "daybreakRed"},
		{"removed", `{"data":[]}`, "cyber", "daybreakRed"},
		{"wrong model", cyberCatalog, "another", "daybreakRed"},
		{"wrong program", cyberCatalog, "cyber", "daybreakBlue"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Only the refreshed catalogue changes; the earlier picker still offered Red.
			lines := strings.Replace(securityReady, `{"id":6,"result":`+cyberCatalog, `{"id":6,"result":`+tc.catalog, 1)
			p := replay(lines)
			s := service(t, p)
			s.Do(t.Context(), operator, "login", "", TestSelection{})
			before, _ := s.Do(t.Context(), operator, "account", "", TestSelection{})
			got, err := s.Do(t.Context(), operator, "test", before.Revision, TestSelection{Model: tc.model, Program: tc.program})
			if err != nil || got.State != "connected" || got.Diagnostic == nil || got.Diagnostic.Outcome != "blocked" ||
				strings.Contains(p.sent.String(), "thread/start") || strings.Contains(p.sent.String(), "turn/start") {
				t.Fatalf("selection was not blocked before sending: %+v %v", got, err)
			}
		})
	}
}

func TestDaybreakBlueChoiceIsNotConvertedToRed(t *testing.T) {
	p := replay(strings.ReplaceAll(securityReady, "daybreakRed", "daybreakBlue") + strings.Replace(isolated, `"modelProvider":"openai"`, `"modelProvider":"openai","model":"cyber"`, 1) + turn + securityAnswer)
	s := service(t, p)
	s.Do(t.Context(), operator, "login", "", TestSelection{})
	before, _ := s.Do(t.Context(), operator, "account", "", TestSelection{})
	got, err := s.Do(t.Context(), operator, "test", before.Revision, TestSelection{Model: "cyber", Program: "daybreakBlue"})
	if err != nil || got.Diagnostic == nil || got.Diagnostic.Outcome != "completed" ||
		!strings.Contains(p.sent.String(), `"cyberAccessProgram":"daybreakBlue"`) || strings.Contains(p.sent.String(), "daybreakRed") {
		t.Fatalf("Blue selection was not honored: %+v %v", got, err)
	}
}

func TestDaybreakRefusalHasNoRetryOrFallback(t *testing.T) {
	p := replay(securityReady + strings.Replace(isolated, `"modelProvider":"openai"`, `"modelProvider":"openai","model":"cyber"`, 1) + `{"id":8,"error":{"code":-32600,"message":"private refusal"}}
{"id":9,"result":{"status":"unsubscribed"}}
`)
	s := service(t, p)
	s.Do(t.Context(), operator, "login", "", TestSelection{})
	before, _ := s.Do(t.Context(), operator, "account", "", TestSelection{})
	got, err := s.Do(t.Context(), operator, "test", before.Revision, TestSelection{Model: "cyber", Program: "daybreakRed"})
	b, _ := json.Marshal(got)
	if err != nil || got.Diagnostic == nil || got.Diagnostic.Outcome != "failed" || got.Diagnostic.Security != nil ||
		strings.Count(p.sent.String(), `"method":"turn/start"`) != 1 || strings.Contains(p.sent.String(), `"cyberAccessProgram":"standard"`) ||
		strings.Contains(string(b), "private") {
		t.Fatalf("refusal was retried, replaced, or reflected: %s %v", b, err)
	}
}

func TestDaybreakDiscardsUnboundedOrUnrelatedOutput(t *testing.T) {
	for _, tc := range []struct{ name, reply string }{
		{"raw text", strings.Replace(securityAnswer, `\"broken_object_authorization\"`, `\"private-token\"`, 1)},
		{"other turn", strings.Replace(securityAnswer, `"turnId":"turn"`, `"turnId":"another"`, 1)},
		{"not mode evidence", strings.Replace(securityAnswer, `{"method":"item/completed"`, `{"method":"model/verification","params":{"threadId":"thread","turnId":"turn","verifications":["trustedAccessForCyber"]}}
{"method":"item/completed"`, 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := replay(securityReady + strings.Replace(isolated, `"modelProvider":"openai"`, `"modelProvider":"openai","model":"cyber"`, 1) + turn + tc.reply)
			s := service(t, p)
			s.Do(t.Context(), operator, "login", "", TestSelection{})
			before, _ := s.Do(t.Context(), operator, "account", "", TestSelection{})
			got, err := s.Do(t.Context(), operator, "test", before.Revision, TestSelection{Model: "cyber", Program: "daybreakRed"})
			b, _ := json.Marshal(got)
			if err != nil || got.Diagnostic == nil || got.Diagnostic.Execution != "unknown" || strings.Contains(string(b), "private") {
				t.Fatalf("untrusted output was reflected or used as mode evidence: %s %v", b, err)
			}
			if tc.name != "not mode evidence" && (got.Diagnostic.Security != nil || got.Diagnostic.Outcome != "failed") {
				t.Fatal("accepted an invalid or unrelated security answer")
			}
		})
	}
}

func TestDaybreakRejectsThreadModelSubstitution(t *testing.T) {
	p := replay(securityReady + strings.Replace(isolated, `"modelProvider":"openai"`, `"modelProvider":"openai","model":"general"`, 1))
	s := service(t, p)
	s.Do(t.Context(), operator, "login", "", TestSelection{})
	before, _ := s.Do(t.Context(), operator, "account", "", TestSelection{})
	got, err := s.Do(t.Context(), operator, "test", before.Revision, TestSelection{Model: "cyber", Program: "daybreakRed"})
	if err != nil || got.State != "unavailable" || !p.closed || strings.Contains(p.sent.String(), "turn/start") {
		t.Fatalf("model substitution reached the turn: %+v %v", got, err)
	}
}
