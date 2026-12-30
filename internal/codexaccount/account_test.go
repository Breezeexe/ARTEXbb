package codexaccount

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

func operator() (int64, error) { return 7, nil }

// Replay the public app-server stdio protocol. The output is also the complete
// record of what would have left ARTEX, including any unintended fallback.
type transcript struct {
	io.Reader
	sent   bytes.Buffer
	closed bool
}

func (p *transcript) Write(b []byte) (int, error) { return p.sent.Write(b) }
func (p *transcript) Close() error                { p.closed = true; return nil }

func replay(lines string) *transcript { return &transcript{Reader: strings.NewReader(lines)} }

const login = `{"id":0,"result":{"userAgent":"codex"}}
{"id":1,"result":{"config":{"cli_auth_credentials_store":"ephemeral","forced_login_method":"chatgpt","model_provider":"openai","chatgpt_base_url":"https://chatgpt.com/backend-api/","openai_base_url":null,"model_providers":{}}}}
{"id":2,"result":{"type":"chatgptDeviceCode","loginId":"login-secret","verificationUrl":"https://auth.openai.com/codex/device","userCode":"ABCD-1234"}}
`

func service(t *testing.T, streams ...*transcript) *Service {
	t.Helper()
	s := &Service{open: func() (io.ReadWriteCloser, error) {
		if len(streams) == 0 {
			t.Fatal("unexpected app-server launch")
		}
		p := streams[0]
		streams = streams[1:]
		return p, nil
	}}
	t.Cleanup(s.Close)
	return s
}

func TestDeviceLoginCodeFormats(t *testing.T) {
	for _, tc := range []struct {
		code  string
		valid bool
	}{
		{"ABCD-1234", true},
		{"ABCD-1234Z", true},
		{"ABCD-123", false},
		{"ABCD-123456", false},
		{"ABCD-1234!", false},
	} {
		t.Run(tc.code, func(t *testing.T) {
			p := replay(strings.Replace(login, "ABCD-1234", tc.code, 1))
			s := service(t, p)
			got, err := s.Do(t.Context(), operator, "login", "", TestSelection{Program: ""})
			if err != nil {
				t.Fatal(err)
			}
			if tc.valid {
				if got.State != "signing_in" || got.UserCode != tc.code || got.Revision == "" || p.closed {
					t.Fatal("expected the unchanged device code and a pending login")
				}
			} else if got.State != "unavailable" || got.UserCode != "" || got.Revision != "" || !p.closed {
				t.Fatal("invalid challenge must be discarded and closed")
			}
		})
	}
}

func TestDeviceLoginAndCancel(t *testing.T) {
	p := replay(login + `{"method":"account/login/completed","params":{"loginId":"login-secret","success":true}}
{"id":3,"result":{"status":"notFound"}}
`)
	s := service(t, p)
	if got, err := s.Do(t.Context(), operator, "account", "", TestSelection{Program: ""}); err != nil || got.State != "signed_out" || got.Daybreak != "unknown" {
		t.Fatalf("idle: %+v %v", got, err)
	}
	start, err := s.Do(t.Context(), operator, "login", "", TestSelection{Program: ""})
	if err != nil || start.State != "signing_in" || start.Revision == "" || start.UserCode != "ABCD-1234" ||
		!strings.Contains(p.sent.String(), `"type":"chatgptDeviceCode"`) {
		t.Fatal("expected a single device login challenge")
	}
	canceled, err := s.Do(t.Context(), operator, "cancel", start.Revision, TestSelection{Program: ""})
	if err != nil || canceled.State != "signed_out" || !p.closed || !strings.Contains(p.sent.String(), `"method":"account/login/cancel"`) {
		t.Fatal("cancel must invalidate the process even if login finished concurrently")
	}
	got, err := s.Do(t.Context(), operator, "account", "", TestSelection{Program: ""})
	b, _ := json.Marshal(got)
	if err != nil || got.State != "signed_out" || got.Revision != "" || strings.Contains(string(b), "ABCD") || strings.Contains(string(b), "secret") {
		t.Fatal("canceled login was reused or disclosed")
	}
}

const connected = `{"method":"account/login/completed","params":{"loginId":"login-secret","success":true}}
{"method":"account/updated","params":{"authMode":"chatgpt"}}
{"id":3,"result":{"account":{"type":"chatgpt","email":"private@example.invalid","planType":"pro"},"userId":"private-id"}}
`

func TestDaybreakIsIndependentAndNeverFallsBack(t *testing.T) {
	for _, tc := range []struct{ name, programs, want string }{
		{"missing", "null", "unknown"},
		{"default", `{"cyber":["standard"],"daybreakAvailability":"default"}`, "unknown"},
		{"denied", `{"cyber":["standard"],"daybreakAvailability":"unavailableForModel"}`, "unavailable"},
		{"enrollment", `{"cyber":[],"daybreakAvailability":"enrollmentRequired"}`, "unavailable"},
		{"available", `{"cyber":["standard","daybreakBlue"],"daybreakAvailability":"available"}`, "available"},
		{"inconsistent", `{"cyber":[],"daybreakAvailability":"available"}`, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := replay(login + connected + `{"id":4,"result":{"data":[{"model":"other","isDefault":false,"availableAccessPrograms":{"daybreakAvailability":"available","cyber":["daybreakBlue"]}},{"model":"default","isDefault":true,"availableAccessPrograms":` + tc.programs + `}],"nextCursor":null}}
`)
			s := service(t, p)
			start, _ := s.Do(t.Context(), operator, "login", "", TestSelection{Program: ""})
			got, err := s.Do(t.Context(), operator, "account", "", TestSelection{Program: ""})
			b, _ := json.Marshal(got)
			if err != nil || got.State != "connected" || got.Daybreak != tc.want || got.Revision != start.Revision ||
				strings.Contains(string(b), "private") || strings.Contains(string(b), "ABCD") {
				t.Fatalf("status: %s %v", b, err)
			}
			if _, err := s.Do(t.Context(), operator, "test", got.Revision, TestSelection{Program: "daybreak"}); err == nil || strings.Contains(p.sent.String(), "thread/start") || strings.Contains(p.sent.String(), "turn/start") {
				t.Fatal("availability alone does not attest execution; must not start a turn")
			}
		})
	}
}

func TestReconnectDiscardsOldConnection(t *testing.T) {
	first := replay(login + connected + `{"id":4,"result":{"data":[]}}
{"id":5,"error":{"message":"secret"}}
`)
	second := replay(login + `{"method":"account/login/completed","params":{"loginId":"stale","success":true}}
{"id":3,"result":{"account":null}}
{"method":"account/login/completed","params":{"loginId":"login-secret","success":false,"error":"secret"}}
{"id":4,"result":{"account":null}}
`)
	s := service(t, first, second)
	start, _ := s.Do(t.Context(), operator, "login", "", TestSelection{Program: ""})
	s.Do(t.Context(), operator, "account", "", TestSelection{Program: ""})
	got, err := s.Do(t.Context(), operator, "logout", start.Revision, TestSelection{Program: ""})
	if err != nil || got.State != "signed_out" || !first.closed || !strings.Contains(first.sent.String(), `"account/logout"`) {
		t.Fatal("logout must detach even on RPC error")
	}
	next, _ := s.Do(t.Context(), operator, "login", "", TestSelection{Program: ""})
	if next.Revision == start.Revision || next.Revision == "" {
		t.Fatal("reused login generation")
	}
	if _, err := s.Do(t.Context(), operator, "logout", start.Revision, TestSelection{Program: ""}); err == nil || second.closed {
		t.Fatal("stale logout reached new login")
	}
	got, _ = s.Do(t.Context(), operator, "account", "", TestSelection{Program: ""})
	if got.State != "signing_in" || got.UserCode != "" {
		t.Fatal("accepted late login or repeated device code")
	}
	got, _ = s.Do(t.Context(), operator, "account", "", TestSelection{Program: ""})
	if got.State != "signed_out" || !second.closed {
		t.Fatal("failed login not cleared")
	}
}

func TestExpiredOrChangedIdentityClearsAccess(t *testing.T) {
	for _, account := range []string{`{"account":null}`, `{"account":{"type":"apiKey"}}`, `{"account":{"type":"chatgpt"},"userId":"changed"}`} {
		p := replay(login + connected + `{"id":4,"result":{"data":[]}}
{"id":5,"result":` + account + `}
`)
		s := service(t, p)
		s.Do(t.Context(), operator, "login", "", TestSelection{Program: ""})
		s.Do(t.Context(), operator, "account", "", TestSelection{Program: ""})
		got, err := s.Do(t.Context(), operator, "account", "", TestSelection{Program: ""})
		if err != nil || got.State != "expired" || got.Daybreak != "unknown" || got.Revision != "" || !p.closed {
			t.Fatalf("account no longer valid: %+v %v", got, err)
		}
	}
}

func TestFailedRefreshRequiresIndependentAccountEvidence(t *testing.T) {
	for _, tc := range []struct{ name, reply, want string }{
		{"expired", `{"id":6,"result":{"account":null}}`, "expired"},
		{"transient", `{"id":6,"result":{"account":{"type":"chatgpt","email":"private@example.invalid"},"userId":"private-id"}}`, "unavailable"},
		{"outage", `{"id":6,"error":{"message":"private"}}`, "unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := replay(login + connected + `{"id":4,"result":{"data":[]}}
{"id":5,"error":{"message":"unauthorized: private detail"}}
` + tc.reply + "\n")
			s := service(t, p, replay(login))
			s.Do(t.Context(), operator, "login", "", TestSelection{Program: ""})
			before, _ := s.Do(t.Context(), operator, "account", "", TestSelection{Program: ""})
			got, err := s.Do(t.Context(), operator, "test", before.Revision, TestSelection{Program: "standard"})
			if err != nil || got.State != tc.want || got.Daybreak != "unknown" || got.Answer != "" ||
				strings.Contains(p.sent.String(), "thread/start") || strings.Count(p.sent.String(), `"refreshToken":true`) != 1 {
				t.Fatalf("unexpected state or retry after refresh: %+v %v", got, err)
			}
			if tc.want == "expired" {
				next, err := s.Do(t.Context(), operator, "login", "", TestSelection{Program: ""})
				if err != nil || next.State != "signing_in" || next.Revision == before.Revision || !p.closed {
					t.Fatal("cannot start a new login after expiration")
				}
			}
		})
	}
}

const ready = login + connected + `{"id":4,"result":{"data":[]}}
{"id":5,"result":{"account":{"type":"chatgpt","email":"private@example.invalid"},"userId":"private-id"}}
{"id":6,"result":{"data":[]}}
`
const isolated = `{"id":7,"result":{"isolatedDynamicTools":true,"modelProvider":"openai","thread":{"id":"thread","ephemeral":true},"sandbox":{"type":"readOnly","networkAccess":false}}}
`
const turn = `{"id":8,"result":{"turn":{"id":"turn","status":"inProgress"}}}
`

func TestOnlyFixedStandardDiagnostic(t *testing.T) {
	p := replay(ready + isolated + turn + `{"method":"item/completed","params":{"threadId":"unrelated","turnId":"turn","item":{"type":"agentMessage","text":"secret"}}}
{"method":"item/completed","params":{"threadId":"thread","turnId":"turn","item":{"type":"agentMessage","text":"4"}}}
{"method":"turn/completed","params":{"threadId":"thread","turn":{"id":"turn","status":"completed"}}}
{"id":9,"result":{"status":"unsubscribed"}}
`)
	s := service(t, p)
	s.Do(t.Context(), operator, "login", "", TestSelection{Program: ""})
	status, _ := s.Do(t.Context(), operator, "account", "", TestSelection{Program: ""})
	got, err := s.Do(t.Context(), operator, "test", status.Revision, TestSelection{Program: "standard"})
	if got.Answer != "4" || got.State != "connected" || err != nil {
		t.Fatalf("diagnostic: %+v %v", got, err)
	}
	out := p.sent.String()
	for _, want := range []string{`"isolatedDynamicTools":true`, `"ephemeral":true`, `"text":"2 + 2 = ?"`, `"cyberAccessProgram":"standard"`, `"thread/unsubscribe"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %s", want)
		}
	}
	for _, secret := range []string{"private", "ABCD", "secret", "apiKey"} {
		if strings.Contains(out, secret) {
			t.Fatal("account data in outgoing RPC")
		}
	}
}

func TestDiagnosticFailsClosed(t *testing.T) {
	for name, tc := range map[string]struct {
		reply   string
		state   string
		started bool
	}{
		"no network attestation": {strings.Replace(isolated, `,"networkAccess":false`, "", 1), "unavailable", false},
		"unexpected tool": {isolated + turn + `{"method":"item/completed","params":{"threadId":"thread","turnId":"turn","item":{"type":"webSearch"}}}
{"method":"item/completed","params":{"threadId":"thread","turnId":"turn","item":{"type":"agentMessage","text":"4"}}}
{"method":"turn/completed","params":{"threadId":"thread","turn":{"id":"turn","status":"completed"}}}
{"id":9,"result":{"status":"unsubscribed"}}
`, "unavailable", true},
		"no isolation": {`{"id":7,"result":{"thread":{"id":"thread","ephemeral":true},"modelProvider":"openai"}}
`, "unavailable", false},
		"reauth": {isolated + turn + `{"method":"turn/completed","params":{"threadId":"thread","turn":{"id":"turn","status":"failed","error":{"codexErrorInfo":"unauthorized","message":"secret"}}}}
`, "expired", true},
		"no tool calls": {isolated + turn + `{"id":100,"method":"item/commandExecution/requestApproval","params":{}}
`, "unavailable", true},
		"no reflected messages": {isolated + turn + `{"method":"item/completed","params":{"threadId":"thread","turnId":"turn","item":{"type":"agentMessage","text":"secret"}}}
{"method":"turn/completed","params":{"threadId":"thread","turn":{"id":"turn","status":"completed"}}}
{"id":9,"result":{"status":"unsubscribed"}}
`, "unavailable", true},
	} {
		t.Run(name, func(t *testing.T) {
			p := replay(ready + tc.reply)
			s := service(t, p)
			s.Do(t.Context(), operator, "login", "", TestSelection{Program: ""})
			status, _ := s.Do(t.Context(), operator, "account", "", TestSelection{Program: ""})
			got, _ := s.Do(t.Context(), operator, "test", status.Revision, TestSelection{Program: "standard"})
			if got.State != tc.state || got.Answer != "" || strings.Contains(p.sent.String(), "turn/start") != tc.started {
				t.Fatalf("unsafe result: %+v", got)
			}
		})
	}
}

func TestLoginRequiresEphemeralChatGPT(t *testing.T) {
	for _, transcript := range []string{
		strings.Replace(login, "ephemeral", "file", 1),
		strings.Replace(login, `"chatgpt"`, `"api"`, 1),
		strings.Replace(login, `"openai"`, `"another"`, 1),
		strings.Replace(login, "https://chatgpt.com/backend-api/", "https://other.invalid/", 1),
		strings.Replace(login, `"openai_base_url":null`, `"openai_base_url":"https://other.invalid/"`, 1),
		strings.Replace(login, `"model_providers":{}`, `"model_providers":{"openai":{}}`, 1),
	} {
		p := replay(transcript)
		s := service(t, p)
		got, _ := s.Do(t.Context(), operator, "login", "", TestSelection{Program: ""})
		if got.State != "unavailable" || got.UserCode != "" || strings.Contains(p.sent.String(), "account/login/start") || !p.closed {
			t.Fatal("started login with unconfirmed settings")
		}
	}
}

func TestInterleavedToolEventsInvalidateDiagnostic(t *testing.T) {
	const result = `{"method":"item/completed","params":{"threadId":"thread","turnId":"turn","item":{"type":"agentMessage","text":"4"}}}
{"method":"turn/completed","params":{"threadId":"thread","turn":{"id":"turn","status":"completed"}}}
`
	const tool = `{"method":"item/started","params":{"threadId":"thread","turnId":"turn","item":{"type":"webSearch"}}}
`
	for name, messages := range map[string]string{
		"before turn acknowledgement": tool + turn + result,
		"while unsubscribing":         turn + result + tool,
	} {
		t.Run(name, func(t *testing.T) {
			p := replay(ready + isolated + messages + `{"id":9,"result":{"status":"unsubscribed"}}
`)
			s := service(t, p)
			s.Do(t.Context(), operator, "login", "", TestSelection{Program: ""})
			status, _ := s.Do(t.Context(), operator, "account", "", TestSelection{Program: ""})
			got, err := s.Do(t.Context(), operator, "test", status.Revision, TestSelection{Program: "standard"})
			if err != nil || got.State != "unavailable" || got.Answer != "" || !p.closed {
				t.Fatal("account stream accepted unexpected tool activity")
			}
		})
	}
}

func TestLoginRequiresIdentifiableAccount(t *testing.T) {
	p := replay(login + strings.Replace(strings.Replace(connected, "private@example.invalid", "", 1), "private-id", "", 1) + `{"id":4,"result":{"data":[]}}
`)
	s := service(t, p)
	s.Do(t.Context(), operator, "login", "", TestSelection{Program: ""})
	got, _ := s.Do(t.Context(), operator, "account", "", TestSelection{Program: ""})
	if got.State == "connected" || !p.closed || strings.Contains(p.sent.String(), "model/list") {
		t.Fatal("accepted unidentifiable account")
	}
}

type stalled struct {
	*transcript
	waiting  chan struct{}
	released chan struct{}
}

func (p *stalled) Read(b []byte) (int, error) {
	n, err := p.Reader.Read(b)
	if err == io.EOF {
		close(p.waiting)
		<-p.released
	}
	return n, err
}

func (p *stalled) Close() error {
	close(p.released)
	return nil
}

func TestLogoutInterruptsInFlightTest(t *testing.T) {
	p := &stalled{replay(ready + isolated + turn), make(chan struct{}), make(chan struct{})}
	s := &Service{open: func() (io.ReadWriteCloser, error) { return p, nil }}
	t.Cleanup(s.Close)
	s.Do(t.Context(), operator, "login", "", TestSelection{Program: ""})
	status, _ := s.Do(t.Context(), operator, "account", "", TestSelection{Program: ""})
	testDone := make(chan Status, 1)
	go func() {
		reply, _ := s.Do(t.Context(), operator, "test", status.Revision, TestSelection{Program: "standard"})
		testDone <- reply
	}()
	select {
	case <-p.waiting:
	case <-time.After(2 * time.Second):
		t.Fatal("turn never started")
	}
	loggedOut := make(chan Status, 1)
	go func() {
		reply, _ := s.Do(t.Context(), operator, "logout", status.Revision, TestSelection{Program: ""})
		loggedOut <- reply
	}()
	select {
	case got := <-loggedOut:
		if got.State != "signed_out" || got.Revision != "" {
			t.Fatal("logout did not remove the active connection")
		}
	case <-time.After(time.Second):
		p.released <- struct{}{}
		t.Fatal("blocked turn prevented logout")
	}
	if stale := <-testDone; stale.State == "connected" || stale.Answer != "" {
		t.Fatal("stale diagnostic survived logout")
	}
}
