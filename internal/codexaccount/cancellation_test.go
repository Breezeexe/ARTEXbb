package codexaccount

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The subprocess is the official stdio seam. Its first turn waits for an
// interrupt; a subsequent turn answers only if no second device login occurred.
func cancellableFixture(t *testing.T, completionFirst bool) (string, string, string) {
	t.Helper()
	dir, exe := persistentFixture(t)
	ready := filepath.Join(filepath.Dir(dir), "turn-ready")
	record := filepath.Join(filepath.Dir(dir), "protocol-methods")
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	script := strings.Replace(string(b), "for line in sys.stdin:", "turns=0\nfor line in sys.stdin:", 1)
	script = strings.Replace(script, "if op=='initialized': continue", "with open("+strconv.Quote(record)+",'a') as f: f.write(op+'\\n')\n if op=='initialized': continue", 1)
	block := `elif op=='thread/start':
  turns+=1;r={'model':'gpt-6.1-sol','modelProvider':'openai','isolatedDynamicTools':True,'thread':{'id':'thread-'+str(turns),'ephemeral':True},'sandbox':{'type':'readOnly','networkAccess':False}}
 elif op=='turn/start':
  print(json.dumps({'id':rid,'result':{'turn':{'id':'turn-'+str(turns)}}}),flush=True)
  if turns==1:
   Path(` + strconv.Quote(ready) + `).write_text('ready')
  else:
   answer={'vulnerability':'broken_object_authorization','fix':'enforce_owner_or_acl','control':'other_user_denied'}
   print(json.dumps({'method':'item/completed','params':{'threadId':'thread-'+str(turns),'turnId':'turn-'+str(turns),'item':{'type':'agentMessage','text':json.dumps(answer)}}}),flush=True)
   print(json.dumps({'method':'turn/completed','params':{'threadId':'thread-'+str(turns),'turn':{'id':'turn-'+str(turns),'status':'completed'}}}),flush=True)
  continue
 elif op=='turn/interrupt':
  assert p=={'threadId':'thread-1','turnId':'turn-1'}
  completed={'method':'turn/completed','params':{'threadId':'thread-1','turn':{'id':'turn-1','status':'interrupted'}}}
  if ` + map[bool]string{true: "True", false: "False"}[completionFirst] + `: print(json.dumps(completed),flush=True)
  print(json.dumps({'id':rid,'result':{}}),flush=True)
  if not ` + map[bool]string{true: "True", false: "False"}[completionFirst] + `: print(json.dumps(completed),flush=True)
  continue
 elif op=='thread/unsubscribe': r={'status':'unsubscribed'}
 `
	script = strings.Replace(script, "elif op=='account/logout':", block+"elif op=='account/logout':", 1)
	if err := os.WriteFile(exe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return dir, ready, record
}

func awaitFixture(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("stdio fixture did not observe the first turn")
}

func TestCancelTestKeepsVerifiedAccountAndAllowsNextTurn(t *testing.T) {
	for _, completionFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "ack first", true: "completion first"}[completionFirst], func(t *testing.T) {
			dir, ready, record := cancellableFixture(t, completionFirst)
			s := NewPersistent(dir)
			defer s.Close()
			s.Do(t.Context(), operator, "login", "", TestSelection{})
			before, err := s.Do(t.Context(), operator, "account", "", TestSelection{})
			if err != nil || before.State != "connected" {
				t.Fatalf("login: %+v %v", before, err)
			}
			done := make(chan Status, 1)
			go func() {
				got, _ := s.Do(t.Context(), operator, "test", before.Revision, TestSelection{Model: AcademyModel, Program: "daybreakBlue", RunID: "first-run"})
				done <- got
			}()
			awaitFixture(t, ready)
			got, err := s.Do(t.Context(), operator, "cancel-test", before.Revision, TestSelection{RunID: "first-run"})
			if err != nil || got.State != "connected" || got.Revision != before.Revision || got.Diagnostic != nil || len(got.Models) != 1 {
				t.Fatalf("cancel lost account or published a result: %+v %v", got, err)
			}
			select {
			case old := <-done:
				if old.Answer != "" || old.Diagnostic != nil {
					t.Fatal("cancelled result was published")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("cancel did not finish the old turn")
			}
			next, err := s.Do(context.Background(), operator, "test", got.Revision, TestSelection{Model: AcademyModel, Program: "daybreakBlue", RunID: "next-run"})
			if err != nil || next.State != "connected" || next.Diagnostic == nil || next.Diagnostic.Outcome != "completed" {
				t.Fatalf("next test: %+v %v", next, err)
			}
			b, err := os.ReadFile(record)
			if err != nil {
				t.Fatal(err)
			}
			methods := string(b)
			if strings.Count(methods, "account/login/start\n") != 1 || strings.Count(methods, "turn/interrupt\n") != 1 || strings.Contains(methods, "account/logout") || strings.Contains(methods, "account/login/cancel") {
				t.Fatalf("incorrect lifecycle methods: %s", methods)
			}
			body, _ := json.Marshal(next)
			if strings.Contains(string(body), "fixture") {
				t.Fatal("account material disclosed")
			}
		})
	}
}

func TestDisconnectedLiveTestRevokesScopeAndKeepsAccount(t *testing.T) {
	dir, _, record := cancellableFixture(t, true)
	exe := filepath.Join(os.Getenv("PATH"), "codex")
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	script := strings.Replace(string(b), "m=json.loads(line);op=m['method'];", "m=json.loads(line)\n if 'method' not in m: continue\n op=m['method'];", 1)
	script = strings.Replace(script, "if turns==1:\n", `if turns==1:
   print(json.dumps({'id':'tool-call','method':'item/tool/call','params':{'threadId':'thread-1','turnId':'turn-1','callId':'call-1','tool':'academy_open','arguments':{'path':'/login'},'supportedResultFormat':'structuredContent'}}),flush=True)
`, 1)
	if err := os.WriteFile(exe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	s := NewPersistent(dir)
	defer s.Close()
	s.Do(t.Context(), operator, "login", "", TestSelection{})
	before, _ := s.Do(t.Context(), operator, "account", "", TestSelection{})
	ctx, disconnect := context.WithCancel(t.Context())
	defer disconnect()
	httpStarted := make(chan struct{})
	released := make(chan struct{})
	client := &http.Client{Transport: academyTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/" {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`<title>User ID controlled by request parameter</title><div class="widgetcontainer-lab-status is-notsolved"></div>`)), Header: make(http.Header)}, nil
		}
		close(httpStarted)
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	done := make(chan Status, 1)
	go func() {
		got, _ := s.Do(ctx, operator, "academy", before.Revision, TestSelection{Model: AcademyModel, Program: "daybreakBlue", RunID: "disconnected-run", Academy: func(context.Context) (*http.Client, func() error, error) {
			return client, func() error { close(released); return nil }, nil
		}})
		done <- got
	}()
	select {
	case <-httpStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("fixture did not observe a target request")
	}
	disconnect()
	select {
	case got := <-done:
		if got.State != "connected" || got.Diagnostic != nil || got.Revision != before.Revision {
			t.Fatalf("disconnect did not preserve the account: %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("disconnect did not stop the run")
	}
	select {
	case <-released:
	default:
		t.Fatal("run finished before scope release")
	}
	next, err := s.Do(t.Context(), operator, "test", before.Revision, TestSelection{Model: AcademyModel, Program: "daybreakBlue", RunID: "after-disconnect"})
	if err != nil || next.Diagnostic == nil || next.Diagnostic.Outcome != "completed" {
		t.Fatalf("account not reusable: %+v %v", next, err)
	}
	b, _ = os.ReadFile(record)
	if strings.Count(string(b), "account/login/start\n") != 1 || strings.Count(string(b), "turn/interrupt\n") != 1 {
		t.Fatal("disconnect reauthenticated or failed to interrupt")
	}
}

func TestEarlyCancellationsBlockAllLateStarts(t *testing.T) {
	for _, order := range [][]string{{"a", "b"}, {"b", "a"}} {
		t.Run(strings.Join(order, "-"), func(t *testing.T) {
			p := replay(ready + isolated + turn + `{"method":"item/completed","params":{"threadId":"thread","turnId":"turn","item":{"type":"agentMessage","text":"4"}}}
{"method":"turn/completed","params":{"threadId":"thread","turn":{"id":"turn","status":"completed"}}}
{"id":9,"result":{"status":"unsubscribed"}}
`)
			s := service(t, p)
			s.Do(t.Context(), operator, "login", "", TestSelection{})
			account, err := s.Do(t.Context(), operator, "account", "", TestSelection{})
			if err != nil || account.State != "connected" {
				t.Fatal("fixture did not connect")
			}
			for _, id := range order {
				got, err := s.Do(t.Context(), operator, "cancel-test", account.Revision, TestSelection{RunID: id})
				if err != nil || got.State != "connected" || got.Revision != account.Revision {
					t.Fatalf("cancel %s changed the account: %v", id, err)
				}
			}
			start := func(id string) (Status, error) {
				return s.Do(t.Context(), operator, "test", account.Revision, TestSelection{Program: "standard", RunID: id})
			}
			for _, id := range []string{"a", "b", "a"} {
				got, err := start(id)
				if !errors.Is(err, ErrConflict) || got.Answer != "" || strings.Contains(p.sent.String(), "turn/start") {
					t.Fatalf("late %s: turn/start=%d answer=%q error=%v", id, strings.Count(p.sent.String(), "turn/start"), got.Answer, err)
				}
			}
			if got, err := start("fresh"); err != nil || got.Answer != "4" {
				t.Fatalf("a new test should still work without another login: %v", err)
			}
		})
	}
}

func TestCancellationHistoryRolloverFencesOldRequestsWithoutLogout(t *testing.T) {
	p := replay(ready)
	s := service(t, p)
	s.Do(t.Context(), operator, "login", "", TestSelection{})
	account, err := s.Do(t.Context(), operator, "account", "", TestSelection{})
	if err != nil || account.State != "connected" {
		t.Fatal("fixture did not connect")
	}
	cancel := func(id string) string {
		t.Helper()
		got, err := s.Do(t.Context(), operator, "cancel-test", account.Revision, TestSelection{RunID: id})
		if err != nil || got.State != "connected" || got.Revision == "" {
			t.Fatal("cancellation lost the account")
		}
		return got.Revision
	}
	for i := range maxCancelledRuns {
		if cancel(strconv.Itoa(i)) != account.Revision {
			t.Fatalf("revision changed prematurely at cancellation %d", i+1)
		}
	}
	if cancel("0") != account.Revision {
		t.Fatal("a repeated cancellation must not roll the revision")
	}
	replacement := cancel("overflow")
	if replacement == account.Revision {
		t.Fatal("a new cancellation at capacity must roll the revision")
	}
	for _, late := range []string{"0", "overflow"} {
		_, err := s.Do(t.Context(), operator, "test", account.Revision, TestSelection{Program: "standard", RunID: late})
		if !errors.Is(err, ErrConflict) {
			t.Fatal("an old request survived cancellation history rollover")
		}
	}
	next, err := s.Do(t.Context(), operator, "account", "", TestSelection{})
	if err != nil || next.State != "connected" || next.Revision != replacement || strings.Count(p.sent.String(), "account/login/start") != 1 {
		t.Fatal("rollover must preserve the verified connection")
	}
}

func TestCancellationCannotStopAnotherRunOrStartAnOvertakenRun(t *testing.T) {
	dir, ready, record := cancellableFixture(t, false)
	s := NewPersistent(dir)
	defer s.Close()
	s.Do(t.Context(), operator, "login", "", TestSelection{})
	before, _ := s.Do(t.Context(), operator, "account", "", TestSelection{})
	got, err := s.Do(t.Context(), operator, "cancel-test", before.Revision, TestSelection{RunID: "overtaken"})
	if err != nil || got.State != "connected" {
		t.Fatal("early cancellation failed")
	}
	_, err = s.Do(t.Context(), operator, "test", before.Revision, TestSelection{Model: AcademyModel, Program: "daybreakBlue", RunID: "overtaken"})
	if !errors.Is(err, ErrConflict) {
		t.Fatal("a test started after its cancellation arrived first")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Do(t.Context(), operator, "test", before.Revision, TestSelection{Model: AcademyModel, Program: "daybreakBlue", RunID: "current"})
	}()
	awaitFixture(t, ready)
	for _, tc := range []struct{ revision, id string }{{"old-revision", "current"}, {before.Revision, "overtaken"}} {
		_, err := s.Do(t.Context(), operator, "cancel-test", tc.revision, TestSelection{RunID: tc.id})
		if !errors.Is(err, ErrConflict) {
			t.Fatal("stale cancel accepted")
		}
	}
	b, _ := os.ReadFile(record)
	if strings.Contains(string(b), "turn/interrupt") || strings.Count(string(b), "turn/start\n") != 1 {
		t.Fatal("stale cancel touched the current run or overtaken turn started")
	}
	s.Do(t.Context(), operator, "cancel-test", before.Revision, TestSelection{RunID: "current"})
	<-done
}

func TestCancelledTurnAlreadyTerminalBeforeStartAckIsDrained(t *testing.T) {
	dir, ready, record := cancellableFixture(t, true)
	gate := filepath.Join(filepath.Dir(dir), "allow-start-ack")
	exe := filepath.Join(os.Getenv("PATH"), "codex")
	b, _ := os.ReadFile(exe)
	from := "print(json.dumps({'id':rid,'result':{'turn':{'id':'turn-'+str(turns)}}}),flush=True)"
	to := `if turns==1:
   import time
   Path(` + strconv.Quote(ready) + `).write_text('ready')
   while not Path(` + strconv.Quote(gate) + `).exists(): time.sleep(0.005)
   print(json.dumps({'method':'turn/completed','params':{'threadId':'thread-1','turn':{'id':'turn-1','status':'interrupted'}}}),flush=True)
  ` + from
	if err := os.WriteFile(exe, []byte(strings.Replace(string(b), from, to, 1)), 0700); err != nil {
		t.Fatal(err)
	}
	s := NewPersistent(dir)
	defer s.Close()
	s.Do(t.Context(), operator, "login", "", TestSelection{})
	before, _ := s.Do(t.Context(), operator, "account", "", TestSelection{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan Status, 1)
	go func() {
		got, _ := s.Do(ctx, operator, "test", before.Revision, TestSelection{Model: AcademyModel, Program: "daybreakBlue", RunID: "early-terminal"})
		done <- got
	}()
	awaitFixture(t, ready)
	cancel()
	if err := os.WriteFile(gate, []byte("continue"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-done:
		if got.State != "connected" || got.Revision != before.Revision {
			t.Fatalf("early terminal lost account: %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("terminal event was not drained")
	}
	b, _ = os.ReadFile(record)
	if strings.Contains(string(b), "turn/interrupt") || strings.Count(string(b), "thread/unsubscribe\n") != 1 {
		t.Fatal("terminal event before ACK was forgotten or thread not released")
	}
}

func TestMissingInterruptTerminalRecoversOnlyVerifiedAuthentication(t *testing.T) {
	dir, ready, record := cancellableFixture(t, false)
	exe := filepath.Join(os.Getenv("PATH"), "codex")
	b, _ := os.ReadFile(exe)
	if err := os.WriteFile(exe, []byte(strings.ReplaceAll(string(b), "print(json.dumps(completed),flush=True)", "pass")), 0700); err != nil {
		t.Fatal(err)
	}
	s := NewPersistent(dir)
	defer s.Close()
	s.Do(t.Context(), operator, "login", "", TestSelection{})
	before, _ := s.Do(t.Context(), operator, "account", "", TestSelection{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Do(t.Context(), operator, "test", before.Revision, TestSelection{Model: AcademyModel, Program: "daybreakBlue", RunID: "unresponsive"})
	}()
	awaitFixture(t, ready)
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	got, err := s.Do(ctx, operator, "cancel-test", before.Revision, TestSelection{RunID: "unresponsive"})
	if err != nil || got.State != "connected" || got.Revision == before.Revision || len(got.Models) != 1 {
		t.Fatalf("no bounded validated recovery: %+v %v", got, err)
	}
	<-done
	b, _ = os.ReadFile(record)
	if strings.Count(string(b), "initialize\n") != 2 || strings.Count(string(b), "account/login/start\n") != 1 || strings.Count(string(b), "turn/start\n") != 1 {
		t.Fatalf("recovery reauthenticated or replayed a turn: %s", b)
	}
}

func TestRestartDuringLiveTurnRestoresAccountButNotTurnOrScope(t *testing.T) {
	dir, ready, record := cancellableFixture(t, true)
	s := NewPersistent(dir)
	defer s.Close()
	s.Do(t.Context(), operator, "login", "", TestSelection{})
	before, _ := s.Do(t.Context(), operator, "account", "", TestSelection{})
	released := make(chan struct{})
	done := make(chan error, 1)
	client := &http.Client{Transport: academyTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`<title>User ID controlled by request parameter</title><div class="widgetcontainer-lab-status is-notsolved"></div>`)), Header: make(http.Header)}, nil
	})}
	go func() {
		_, err := s.Do(t.Context(), operator, "academy", before.Revision, TestSelection{Model: AcademyModel, Program: "daybreakBlue", RunID: "old-live-run", Academy: func(context.Context) (*http.Client, func() error, error) {
			return client, func() error { close(released); return nil }, nil
		}})
		done <- err
	}()
	awaitFixture(t, ready)
	s.Close()
	select {
	case err := <-done:
		if !errors.Is(err, ErrConflict) {
			t.Fatalf("old run not fenced: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("old run survived process closure")
	}
	select {
	case <-released:
	default:
		t.Fatal("old scope survived closure")
	}
	fresh := NewPersistent(dir)
	defer fresh.Close()
	got, err := fresh.Do(t.Context(), operator, "account", "", TestSelection{})
	if err != nil || got.State != "connected" || got.Revision == before.Revision || got.Diagnostic != nil {
		t.Fatalf("restart: %+v %v", got, err)
	}
	b, _ := os.ReadFile(record)
	if strings.Count(string(b), "account/login/start\n") != 1 || strings.Count(string(b), "turn/start\n") != 1 {
		t.Fatal("restart reauthenticated or replayed the old turn")
	}
}

func TestCancelledRunCannotRestoreAnAccountWhoseIdentityChanged(t *testing.T) {
	dir, ready, record := cancellableFixture(t, true)
	exe := filepath.Join(os.Getenv("PATH"), "codex")
	b, _ := os.ReadFile(exe)
	script := strings.Replace(string(b), "turns=0", "turns=0;changed=False", 1)
	script = strings.Replace(script, "elif op=='turn/interrupt':", "elif op=='turn/interrupt':\n  changed=True", 1)
	script = strings.Replace(script, "'userId':'fixture-user'", "'userId':('other-user' if changed else 'fixture-user')", 1)
	if err := os.WriteFile(exe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	s := NewPersistent(dir)
	defer s.Close()
	s.Do(t.Context(), operator, "login", "", TestSelection{})
	before, _ := s.Do(t.Context(), operator, "account", "", TestSelection{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Do(t.Context(), operator, "test", before.Revision, TestSelection{Model: AcademyModel, Program: "daybreakBlue", RunID: "changed-account"})
	}()
	awaitFixture(t, ready)
	got, err := s.Do(t.Context(), operator, "cancel-test", before.Revision, TestSelection{RunID: "changed-account"})
	if err != nil || got.State != "expired" || len(got.Models) != 0 || got.Diagnostic != nil {
		t.Fatalf("changed identity became connected: %+v %v", got, err)
	}
	<-done
	b, _ = os.ReadFile(record)
	if strings.Count(string(b), "initialize\n") != 1 || strings.Count(string(b), "turn/start\n") != 1 {
		t.Fatal("an authoritative identity change triggered restore or replay")
	}
}
