package server

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/llmrec"
	"github.com/Autumn-27/norma/llm"
)

// Use the production provider interface without an account or a network call.
type programReply func(context.Context, llm.CompletionRequest) (string, error)

func (reply programReply) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	text, err := reply(ctx, req)
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock(text)}}, "end_turn", llm.Usage{}, err
}

func (reply programReply) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		text, err := reply(ctx, req)
		if yield(llm.StreamEvent{Type: llm.SETextDelta, Text: text}, err) && err == nil &&
			yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "end_turn"}, nil) {
			yield(llm.StreamEvent{Type: llm.SEMessageStop}, nil)
		}
	}
}

type chatResponse struct {
	ID        int64  `json:"id"`
	CompanyID int64  `json:"company_id"`
	Title     string `json:"title"`
	Revision  int64  `json:"revision"`
	Turns     []struct {
		User, Assistant string
		Remember        bool
	} `json:"turns"`
}

func chatsPath(companyID int64) string {
	return fmt.Sprintf("/api/programs/%d/chats", companyID)
}

func TestProgramChatLocalWorkspace(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	start := func(provider llm.Provider) (http.Handler, string) {
		s := &Server{m: f.s.m, llmOn: provider != nil, llmDirect: provider}
		WithLocalWorkspace(netip.MustParseAddr("172.29.0.1"))(s)
		h := s.Handler()
		return h, openWorkspace(t, h)
	}
	const message = "  Сохрани переносы\r\nПривет!  "
	const answer = "  Здравствуйте!\nКак дела?  "
	h, token := start(programReply(func(_ context.Context, req llm.CompletionRequest) (string, error) {
		if len(req.Tools) != 0 || len(req.Messages) != 1 || req.Messages[0].Text() != message {
			t.Fatal("expected only the original operator text and no tools")
		}
		return answer, nil
	}))
	base := chatsPath(f.company)
	body := `{"message":"  Сохрани переносы\r\nПривет!  ","remember":false,"expected_revision":0}`
	w := workspaceHTTP(t, h, workspaceRequest("POST", base, token, body), 201)
	assertPolicyResponse(t, w, 201)
	created := readPolicyResponse[chatResponse](t, w)
	if created.ID <= 0 || created.CompanyID != f.company || created.Revision != 1 || created.Title != "Сохрани переносы" ||
		len(created.Turns) != 1 || created.Turns[0].User != message || created.Turns[0].Assistant != answer || created.Turns[0].Remember {
		t.Fatalf("wrong first turn: %+v", created)
	}

	// A new local session can read history even with the provider disconnected.
	h, token = start(nil)
	path := fmt.Sprintf("%s/%d", base, created.ID)
	w = workspaceHTTP(t, h, workspaceRequest("GET", path, token, ""), 200)
	if got := readPolicyResponse[chatResponse](t, w); !reflect.DeepEqual(got, created) {
		t.Fatalf("history changed after reopen: %+v", got)
	}
	w = workspaceHTTP(t, h, workspaceRequest("GET", base, token, ""), 200)
	list := readPolicyResponse[[]chatResponse](t, w)
	created.Turns = nil
	if !reflect.DeepEqual(list, []chatResponse{created}) {
		t.Fatalf("unexpected chat list: %+v", list)
	}
	workspaceHTTP(t, h, workspaceRequest("POST", base, token, body), 503)
	workspaceHTTP(t, h, workspaceRequest("GET", path, "", ""), 401)
}

func TestProgramChatDelayedReply(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	a, b := chatsPath(f.company), chatsPath(f.other)
	const first = `{"message":"Привет из А","remember":false,"expected_revision":0}`
	const next = `{"message":"Продолжим А","remember":false,"expected_revision":1}`
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	f.s.llmOn = true
	f.s.llmDirect = programReply(func(ctx context.Context, req llm.CompletionRequest) (string, error) {
		switch req.Messages[len(req.Messages)-1].Text() {
		case "Привет из А":
			return "Первый ответ А", nil
		case "Продолжим А":
			if len(req.Messages) != 3 || req.Messages[0].Text() != "Привет из А" ||
				req.Messages[1].Role != llm.RoleAssistant || req.Messages[1].Text() != "Первый ответ А" {
				t.Error("provider did not receive the original conversation")
			}
			close(entered)
			select {
			case <-release:
				return "Поздний ответ А", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		case "Вопрос Б":
			if len(req.Messages) != 1 {
				t.Error("history leaked to B")
			}
			return "Ответ Б", nil
		default:
			t.Error("unexpected provider request")
			return "", fmt.Errorf("unexpected request")
		}
	})
	start := readPolicyResponse[chatResponse](t, f.expect(t, 201, "POST", a, first))
	path := fmt.Sprintf("%s/%d", a, start.ID)
	foreign := fmt.Sprintf("%s/%d", b, start.ID)
	f.expect(t, 404, "GET", foreign, "")
	f.expect(t, 404, "POST", foreign, next)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- f.request("POST", path, f.token, next, nil) }()
	select {
	case <-entered:
	case w := <-done:
		t.Fatalf("request ended before the provider was invoked: %d", w.Code)
	case <-time.After(5 * time.Second):
		t.Fatal("provider never received the request")
	}

	// B can read and write while the reply for A is outstanding.
	other := readPolicyResponse[chatResponse](t, f.expect(t, 201, "POST", b,
		`{"message":"Вопрос Б","remember":false,"expected_revision":0}`))
	bPath := fmt.Sprintf("%s/%d", b, other.ID)
	if got := readPolicyResponse[chatResponse](t, f.expect(t, 200, "GET", path, "")); !reflect.DeepEqual(got, start) {
		t.Fatal("partial turn was visible")
	}
	unblock()
	w := <-done
	assertPolicyResponse(t, w, 200)
	updated := readPolicyResponse[chatResponse](t, w)
	if updated.ID != start.ID || updated.CompanyID != f.company || updated.Revision != 2 || len(updated.Turns) != 2 ||
		updated.Turns[1].User != "Продолжим А" || updated.Turns[1].Assistant != "Поздний ответ А" {
		t.Fatalf("delayed reply not attached to its original conversation: %+v", updated)
	}
	f.expect(t, 409, "POST", path, next)
	for url, want := range map[string]chatResponse{path: updated, bPath: other} {
		got := readPolicyResponse[chatResponse](t, f.expect(t, 200, "GET", url, ""))
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("wrong conversation at %s: %+v", url, got)
		}
	}
	list := readPolicyResponse[[]chatResponse](t, f.expect(t, 200, "GET", b, ""))
	if len(list) != 1 || list[0].ID != other.ID || list[0].CompanyID != f.other || list[0].Title != "Вопрос Б" {
		t.Fatalf("B catalog = %+v", list)
	}
}

func TestProgramChatMemoryStaysInProgram(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	a, b := chatsPath(f.company), chatsPath(f.other)
	var captured string
	f.s.llmOn = true
	f.s.llmDirect = llmrec.Wrap(programReply(func(_ context.Context, req llm.CompletionRequest) (string, error) {
		data, err := json.Marshal(req)
		captured = string(data)
		return "Не переносить ответ модели", err
	}), f.pg, "test-model", "test-profile", "", "", nil)
	post := func(base, message string, remember bool) {
		t.Helper()
		w := f.expect(t, 201, "POST", base, fmt.Sprintf(`{"message":%q,"remember":%t,"expected_revision":0}`, message, remember))
		chat := readPolicyResponse[chatResponse](t, w)
		if len(chat.Turns) != 1 || chat.Turns[0].User != message || chat.Turns[0].Remember != remember {
			t.Fatal("memory must not be copied into the visible conversation")
		}
	}
	post(a, "Заметка Альфа", true)
	for i := 1; i <= 8; i++ {
		post(a, fmt.Sprintf("Дополнение %d", i), true)
	}
	post(a, "Только в одной беседе", false)
	post(b, "Заметка Бета", true)
	if strings.Contains(captured, "Альфа") || strings.Contains(captured, "одной беседе") {
		t.Fatal("program B received material from A")
	}
	f.token = f.login(t, artexUsername)
	for base, want := range map[string]string{a: "Альфа", b: "Бета"} {
		post(base, "Что ты помнишь?", false)
		if !strings.Contains(captured, want) || strings.Contains(captured, "одной беседе") ||
			strings.Contains(captured, "ответ модели") || strings.Contains(captured, "Альфа") && strings.Contains(captured, "Бета") {
			t.Fatalf("provider did not receive just the selected memory for %s", want)
		}
	}
	// Even an enabled global debug recorder must not retain program chat bodies.
	w := f.request("GET", "/api/llm/records", f.token, "", nil)
	if w.Code != 200 || readPolicyResponse[struct{ Total int }](t, w).Total != 0 {
		t.Fatal("program chat appeared in the global LLM recorder")
	}
	w = f.request("GET", "/api/conversations", f.token, "", nil)
	if w.Code != 200 || len(readPolicyResponse[struct{ Conversations []any }](t, w).Conversations) != 0 {
		t.Fatal("program chat appeared in the global conversation catalog")
	}
	t.Run("shared knowledge stays empty", func(t *testing.T) {
		w := f.request("GET", "/api/knowledge", f.token, "", nil)
		assertPolicyResponse(t, w, 200)
		if notes := readPolicyResponse[struct{ Notes []any }](t, w).Notes; notes == nil || len(notes) != 0 {
			t.Fatal("shared knowledge must not contain conversation or memory entries")
		}
	})
}

// Use the actual local workspace API. B's first send releases the blocked
// reply to A, so the browser test does not depend on network timing.
func TestProgramChatBrowser(t *testing.T) {
	if os.Getenv("ARTEX_TEST_CHAT_BROWSER") != "1" {
		t.Skip("set ARTEX_TEST_CHAT_BROWSER=1 after npm run build:static")
	}
	f := newPolicyHTTPFixture(t)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	f.s.llmOn = true
	f.s.llmDirect = programReply(func(ctx context.Context, req llm.CompletionRequest) (string, error) {
		last := req.Messages[len(req.Messages)-1].Text()
		switch {
		case last == "Цвет Альфы — синий.\nВторая строка.":
			return "Запомнил цвет.", nil
		case last == "Подожди ответа":
			select {
			case <-release:
				return "Поздний ответ Альфы", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		case last == "Только Бета" && len(req.Messages) == 1:
			unblock()
			return "Ответ Беты", nil
		case strings.Contains(last, "Какой цвет?") && strings.Contains(last, "синий") && !strings.Contains(last, "Бета"):
			return "Синий.", nil
		default:
			return "", fmt.Errorf("unexpected chat context")
		}
	})
	f.runWorkspaceBrowser(t, "scripts/program-chat-browser.mjs",
		"GET "+policyCollectionPath, "GET "+documentsRoute,
		"GET "+programChatsRoute, "POST "+programChatsRoute,
		"GET "+programChatRoute, "POST "+programChatRoute)
}

func TestProgramChatRejectsUnboundInputAndRevokedSession(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	base := chatsPath(f.company)
	const body = `{"message":"Проверка","remember":true,"expected_revision":0}`
	calls := 0
	f.s.llmOn = true
	f.s.llmDirect = programReply(func(_ context.Context, req llm.CompletionRequest) (string, error) {
		calls++
		if _, err := f.pg.RevokeUserSessions(f.actor); err != nil {
			t.Fatal(err)
		}
		return "Ответ после отзыва", nil
	})
	assertPolicyResponse(t, f.request("POST", base, "", body, nil), 401)
	for _, bad := range []string{
		`{"message":"нет","company_id":1,"remember":false,"expected_revision":0}`,
		`{"message":"нет","remember":true,"expected_revision":null}`,
		`{"message":"нет","remember":true,"remember":false,"expected_revision":0}`,
		`{"message":"  ","remember":true,"expected_revision":0}`,
		`{"message":"\ud800","remember":false,"expected_revision":0}`,
		`{"message":"Authorization: Bearer abcdef1234567890","remember":true,"expected_revision":0}`,
		`{"message":"Authorization: Basic YTpi","remember":true,"expected_revision":0}`,
	} {
		f.expect(t, 400, "POST", base, bad)
	}
	f.expect(t, 400, "POST", chatsPath(0), body)
	f.expect(t, 400, "POST", base+"?company_id=2", body)
	f.expect(t, 400, "POST", base+"/1", body)
	f.expect(t, 404, "POST", chatsPath(f.other+1000), body)
	if calls != 0 {
		t.Fatal("invalid input reached the provider")
	}
	w := f.expect(t, 401, "POST", base, body)
	if calls != 1 || strings.Contains(w.Body.String(), "Ответ после отзыва") {
		t.Fatal("reply released to a revoked session")
	}
	f.token = f.login(t, artexUsername)
	if got := readPolicyResponse[[]chatResponse](t, f.expect(t, 200, "GET", base, "")); len(got) != 0 {
		t.Fatal("a rejected message created a conversation")
	}
}

func TestProgramChatStaleCompletionDoesNotReplaceNewTurn(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	base := chatsPath(f.company)
	var path string
	f.s.llmOn = true
	f.s.llmDirect = programReply(func(_ context.Context, req llm.CompletionRequest) (string, error) {
		if req.Messages[len(req.Messages)-1].Text() == "Медленно" {
			f.expect(t, 200, "POST", path, `{"message":"Быстро","remember":false,"expected_revision":1}`)
			return "Устаревший ответ", nil
		}
		return "Сохранённый ответ", nil
	})
	first := readPolicyResponse[chatResponse](t, f.expect(t, 201, "POST", base,
		`{"message":"Первая реплика","remember":false,"expected_revision":0}`))
	path = fmt.Sprintf("%s/%d", base, first.ID)
	f.expect(t, 409, "POST", path, `{"message":"Медленно","remember":true,"expected_revision":1}`)
	got := readPolicyResponse[chatResponse](t, f.expect(t, 200, "GET", path, ""))
	if got.Revision != 2 || len(got.Turns) != 2 || got.Turns[1].User != "Быстро" || got.Turns[1].Assistant != "Сохранённый ответ" {
		t.Fatalf("concurrent write corrupted conversation: %+v", got)
	}
}

func TestProgramChatKeepsFailedExchangePrivate(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	base := chatsPath(f.company)
	f.s.llmOn = true
	calls := 0
	f.s.llmDirect = programReply(func(_ context.Context, req llm.CompletionRequest) (string, error) {
		calls++
		return "", fmt.Errorf("provider echoed %s", req.Messages[0].Text())
	})
	f.s.llmProv = programReply(func(_ context.Context, _ llm.CompletionRequest) (string, error) {
		t.Error("private conversation was sent to the shared failover pool")
		return "", fmt.Errorf("unexpected fallback")
	})
	w := f.expect(t, 502, "POST", base, `{"message":"Личная заметка","remember":true,"expected_revision":0}`)
	if calls != 1 || strings.Contains(w.Body.String(), "Личная заметка") {
		t.Fatal("expected one private attempt and a generic error")
	}
	if got := readPolicyResponse[[]chatResponse](t, f.expect(t, 200, "GET", base, "")); len(got) != 0 {
		t.Fatal("provider failure left a partial conversation")
	}
}

type partialChatReply struct{ stop string }

func (p partialChatReply) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("Незаконченный ответ")}}, p.stop, llm.Usage{}, nil
}

func (p partialChatReply) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		if !yield(llm.StreamEvent{Type: llm.SETextDelta, Text: "Незаконченный ответ"}, nil) {
			return
		}
		// The stream ends without a final message stop.
		yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: p.stop}, nil)
	}
}

type streamOnlyChatReply struct{ programReply }

func (streamOnlyChatReply) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	return llm.Message{}, "", llm.Usage{}, fmt.Errorf("streaming profile does not support atomic completion")
}

func TestProgramChatRespectsStreamingProfile(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	f.s.llmOn, f.s.llmCfg.Stream = true, true
	f.s.llmCfg.MaxTokens = 512
	f.s.llmDirect = streamOnlyChatReply{programReply(func(_ context.Context, req llm.CompletionRequest) (string, error) {
		if req.Messages[0].Text() != "Привет" || req.MaxTokens != 512 {
			t.Fatal("unexpected message or output token budget")
		}
		return "Ответ из потока", nil
	})}
	w := f.expect(t, 201, "POST", chatsPath(f.company), `{"message":"Привет","remember":false,"expected_revision":0}`)
	got := readPolicyResponse[chatResponse](t, w)
	if len(got.Turns) != 1 || got.Turns[0].Assistant != "Ответ из потока" {
		t.Fatalf("streamed completion was not saved: %+v", got)
	}
	path := fmt.Sprintf("%s/%d", chatsPath(f.company), got.ID)
	f.s.llmDirect = partialChatReply{stop: "end_turn"}
	f.expect(t, 502, "POST", path, `{"message":"Ещё","remember":true,"expected_revision":1}`)
	if saved := readPolicyResponse[chatResponse](t, f.expect(t, 200, "GET", path, "")); !reflect.DeepEqual(saved, got) {
		t.Fatal("interrupted stream changed stored history")
	}
}

func TestProgramChatReadDoesNotInvokeProvider(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	base := chatsPath(f.company)
	const body = `{"message":"Вопрос","remember":false,"expected_revision":0}`
	f.s.llmOn = true
	calls := 0
	f.s.llmDirect = programReply(func(_ context.Context, req llm.CompletionRequest) (string, error) {
		calls++
		return "Ответ", nil
	})
	created := readPolicyResponse[chatResponse](t, f.expect(t, 201, "POST", base, body))
	path := fmt.Sprintf("%s/%d", base, created.ID)
	f.expect(t, 200, "HEAD", base, "")
	f.expect(t, 200, "HEAD", path, "")
	if calls != 1 {
		t.Fatal("reading a chat unexpectedly invoked the provider")
	}
	for _, stop := range []string{"max_tokens", "tool_use"} {
		f.s.llmDirect = partialChatReply{stop: stop}
		f.expect(t, 502, "POST", path, `{"message":"Ещё","remember":true,"expected_revision":1}`)
	}
	if got := readPolicyResponse[chatResponse](t, f.expect(t, 200, "GET", path, "")); !reflect.DeepEqual(got, created) {
		t.Fatal("incomplete reply changed stored history")
	}
}
