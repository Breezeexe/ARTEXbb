package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
)

const notesURL = "/api/knowledge"

type noteResponse struct {
	ID        int64                               `json:"id"`
	Title     string                              `json:"title"`
	Tags      []string                            `json:"tags"`
	Content   string                              `json:"content"`
	Links     []struct{ URL, Description string } `json:"links"`
	UpdatedAt string                              `json:"updated_at"`
}

func TestKnowledgeLocalWorkspace(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	start := func() http.Handler {
		s := &Server{m: f.s.m}
		WithLocalWorkspace(netip.MustParseAddr("172.29.0.1"))(s)
		return s.Handler()
	}
	h := start()
	token := openWorkspace(t, h)
	// No selection or program is required, even for the first note.
	for _, id := range []int64{f.company, f.other} {
		path := fmt.Sprintf("/api/companies/%d", id)
		workspaceHTTP(t, h, workspaceRequest("DELETE", path, token, confirmProgram(id)), 200)
	}
	directory := workspaceHTTP(t, h, workspaceRequest("GET", "/api/companies", token, ""), 200)
	if len(readPolicyResponse[[]json.RawMessage](t, directory)) != 0 {
		t.Fatal("expected an empty program directory")
	}
	var requests atomic.Int32
	page := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}))
	defer page.Close()

	addr := page.URL + "/путь?a=one&b=two"
	body := fmt.Sprintf(`{"title":"Статья","tags":["Книги","日本語"],"content":"  # Текст\r\n\n例  \n","links":[{"url":%q,"description":"Автор"}]}`, addr)
	w := workspaceHTTP(t, h, workspaceRequest("POST", notesURL, token, body), 201)
	assertPolicyResponse(t, w, 201)
	created := readPolicyResponse[noteResponse](t, w)
	if created.ID <= 0 || created.UpdatedAt == "" || created.Title != "Статья" ||
		!reflect.DeepEqual(created.Tags, []string{"Книги", "日本語"}) || created.Content != "  # Текст\r\n\n例  \n" ||
		len(created.Links) != 1 || created.Links[0].URL != addr || created.Links[0].Description != "Автор" {
		t.Fatalf("changed note: %+v", created)
	}

	h = start()
	token = openWorkspace(t, h)
	path := fmt.Sprintf("%s/%d", notesURL, created.ID)
	w = workspaceHTTP(t, h, workspaceRequest("GET", path, token, ""), 200)
	assertPolicyResponse(t, w, 200)
	if got := readPolicyResponse[noteResponse](t, w); !reflect.DeepEqual(got, created) {
		t.Fatalf("note changed on reopen: %+v", got)
	}
	fields := readPolicyResponse[map[string]json.RawMessage](t, w)
	for _, key := range []string{"company_id", "revision", "history"} {
		if _, ok := fields[key]; ok {
			t.Fatalf("unexpected %s in shared note", key)
		}
	}
	if requests.Load() != 0 {
		t.Fatal("saving or viewing a note fetched a linked page")
	}
}

func TestKnowledgeSearchAndProgramIndependence(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	f.expect(t, 201, "POST", documentsPath(f.company), firstDocument)
	search := func(query, tag string, want ...string) {
		t.Helper()
		path := notesURL + "?q=" + url.QueryEscape(query) + "&tag=" + url.QueryEscape(tag)
		w := f.expect(t, 200, "GET", path, "")
		catalog := readPolicyResponse[struct {
			Notes []noteResponse
			Tags  []string
		}](t, w)
		if catalog.Notes == nil || catalog.Tags == nil || len(catalog.Notes) != len(want) {
			t.Fatalf("q=%q tag=%q: got %+v, want %v", query, tag, catalog, want)
		}
		for i, note := range catalog.Notes {
			if note.Title != want[i] || note.ID <= 0 || note.Content != "" || note.Links != nil {
				t.Fatalf("unexpected summary: %+v", note)
			}
		}
		if len(want) != 0 && !slices.Equal(catalog.Tags, []string{"Books", "C++", "История"}) {
			t.Fatalf("filter choices changed with results: %v", catalog.Tags)
		}
	}
	search("", "") // Private program documents are not automatically copied.
	for _, body := range []string{
		`{"title":"A","content":"Заметки 100%_","tags":["Books","C++"],"links":[{"url":"https://example.invalid/path","description":"СТАТЬЯ"}]}`,
		`{"title":"B","content":"заметки 1000","tags":["История"],"links":[]}`,
		`{"title":"C","content":"","tags":["Books"],"links":[]}`,
	} {
		f.expect(t, 201, "POST", notesURL, body)
	}
	search("", "", "C", "B", "A")
	search("ЗАМЕТКИ", "", "B", "A")
	search("", "Books", "C", "A")
	search("заметки", "Books", "A")
	search("заметки", "Book")
	search("100%_", "", "A")
	search("статья", "C++", "A")
	search("example.invalid", "", "A")
	search("books", "", "C", "A")
	search("c", "Books", "C", "A")

	if w := f.request("DELETE", fmt.Sprintf("/api/companies/%d", f.other), f.token, confirmProgram(f.other), nil); w.Code != 200 {
		t.Fatalf("delete other program: %d", w.Code)
	}
	search("", "", "C", "B", "A")
}

func TestKnowledgeReplaceAndDelete(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	const first = `{"title":"Первая","tags":["Старое"],"content":"Удаляемый текст","links":[{"url":"https://example.invalid","description":"Книга"}]}`
	note := readPolicyResponse[noteResponse](t, f.expect(t, 201, "POST", notesURL, first))
	path := fmt.Sprintf("%s/%d", notesURL, note.ID)
	edit := fmt.Sprintf(`{"title":"Итог","tags":[],"content":"**Русский текст**\n","links":[],"expected_updated_at":%q}`, note.UpdatedAt)
	updated := readPolicyResponse[noteResponse](t, f.expect(t, 200, "PUT", path, edit))
	if updated.ID != note.ID || updated.Title != "Итог" || updated.Content != "**Русский текст**\n" ||
		updated.UpdatedAt == note.UpdatedAt || updated.Tags == nil || updated.Links == nil || len(updated.Tags)+len(updated.Links) != 0 {
		t.Fatalf("partial replacement: %+v", updated)
	}
	remove := func(n noteResponse) string {
		return fmt.Sprintf(`{"expected_updated_at":%q}`, n.UpdatedAt)
	}
	f.expect(t, 409, "PUT", path, edit)
	f.expect(t, 409, "DELETE", path, remove(note))
	if got := readPolicyResponse[noteResponse](t, f.expect(t, 200, "GET", path, "")); !reflect.DeepEqual(got, updated) {
		t.Fatalf("stale edit or delete changed the saved note: %+v", got)
	}
	empty := func(query string) {
		t.Helper()
		w := f.expect(t, 200, "GET", notesURL+query, "")
		catalog := readPolicyResponse[struct{ Notes, Tags []json.RawMessage }](t, w)
		if catalog.Notes == nil || catalog.Tags == nil || len(catalog.Notes)+len(catalog.Tags) != 0 {
			t.Fatalf("unexpected catalog after removal: %s", w.Body)
		}
	}
	empty("?q=" + url.QueryEscape("Удаляемый"))
	f.expect(t, 204, "DELETE", path, remove(updated))
	f.expect(t, 404, "GET", path, "")
	f.expect(t, 404, "PUT", path, edit)
	f.expect(t, 404, "DELETE", path, remove(updated))
	empty("")
}

func TestKnowledgeValidatesOperatorAndData(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	const body = `{"title":"Статья","tags":[],"content":"","links":[]}`
	for _, bad := range []string{
		`{"title":" ","tags":[],"content":"","links":[]}`,
		`{"title":"A","tags":[],"content":null,"links":[]}`,
		`{"title":"A","tags":[],"content":"\ud800","links":[]}`,
		`{"title":"A","tags":[],"content":"","links":[],"company_id":1}`,
		`{"title":"A","tags":[],"content":"","links":[{"url":"https://example.invalid"}]}`,
		`{"title":"A","tags":[],"content":"","links":[{"url":"javascript:alert(1)","description":"No"}]}`,
		`{"title":"A","tags":[],"content":"","links":[{"url":"https://user@example.invalid","description":"No"}]}`,
		`{"title":"A","tags":[],"content":"","links":[{"url":"https://example.invalid:65536/","description":"No"}]}`,
	} {
		f.expect(t, 400, "POST", notesURL, bad)
	}
	for _, query := range []string{"?company_id=1", "?q=a&q=b", "?q=%00", "?tag=%ff"} {
		f.expect(t, 400, "GET", notesURL+query, "")
	}
	for _, method := range []string{"GET", "POST", "PUT", "DELETE"} {
		path := notesURL
		if method == "PUT" || method == "DELETE" {
			path += "/1"
		}
		assertPolicyResponse(t, f.request(method, path, "", "", nil), 401)
	}
	r := httptest.NewRequest("POST", notesURL, nil)
	r.Header.Set("Authorization", "Bearer "+f.token)
	r.Body = bodyWithAction(body, func() {
		f.exec(t, "UPDATE public.user_sessions SET revoked_at=now()")
	})
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	assertPolicyResponse(t, w, 401)
	f.token = f.login(t, artexUsername)
	catalog := readPolicyResponse[struct{ Notes []noteResponse }](t, f.expect(t, 200, "GET", notesURL, ""))
	if len(catalog.Notes) != 0 {
		t.Fatal("invalid or revoked write reached the catalog")
	}
}

func TestKnowledgeBrowser(t *testing.T) {
	if os.Getenv("ARTEX_TEST_KNOWLEDGE_BROWSER") != "1" {
		t.Skip("set ARTEX_TEST_KNOWLEDGE_BROWSER=1 after npm run build:static")
	}
	f := newPolicyHTTPFixture(t)
	f.expect(t, 201, "POST", notesURL, `{"title":"Другая запись","content":"Пример","tags":["Работа"],"links":[]}`)
	f.runWorkspaceBrowser(t, "scripts/knowledge-browser.mjs", knowledgePath, knowledgePath+"/",
		"GET "+policyCollectionPath, "GET "+documentsRoute)
}
