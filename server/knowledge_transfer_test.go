package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	exportURL = notesURL + "/export"
	importURL = notesURL + "/import"
	plainNote = `{"title":"Вторая","tags":[],"content":"","links":[]}`
)

func TestKnowledgeExportOnlySavedNoteFields(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	f.expect(t, 201, "POST", documentsPath(f.company), firstDocument)
	f.expect(t, 201, "POST", policyPath(f.other, ""), policyDraftBody)
	rejected := readPolicyResponse[proposalSummary](t, f.expect(t, 201, "POST", proposalsURL, suggestedNote))
	f.expect(t, 204, "POST", rejected.path()+"/reject", "{}")
	f.expect(t, 201, "POST", proposalsURL, `{"title":"Pending","content":"Unreviewed","tags":[],"links":[]}`)
	const article = `{"title":"Книга","tags":["日本語","Чтение"],"content":"  # Текст\r\n\n例  \n","links":[{"url":"https://example.invalid/путь?a=one&b=two","description":"Автор"}]}`
	f.expect(t, 201, "POST", notesURL, article)
	f.expect(t, 201, "POST", notesURL, plainNote)

	w := f.expect(t, 200, "GET", exportURL, "")
	if w.Header().Get("Content-Disposition") != `attachment; filename="knowledge.json"` || w.Header().Get("Content-Type") != "application/json" {
		t.Fatal("expected a downloadable JSON file")
	}
	// Compare the entire document, including the key sets at every level.
	var want any
	if err := json.Unmarshal([]byte(`{"version":1,"notes":[`+plainNote+","+article+`]}`), &want); err != nil {
		t.Fatal(err)
	}
	if got := readPolicyResponse[any](t, w); !reflect.DeepEqual(got, want) {
		t.Fatal("download changed the saved notes or included non-portable data")
	}
}

func TestKnowledgeTransferBetweenLocalWorkspaces(t *testing.T) {
	open := func() func(string, string, string) *httptest.ResponseRecorder {
		f := newPolicyHTTPFixture(t)
		s := &Server{m: f.s.m}
		WithLocalWorkspace(netip.MustParseAddr("172.29.0.1"))(s)
		h := s.Handler()
		token := openWorkspace(t, h)
		return func(method, path, body string) *httptest.ResponseRecorder {
			t.Helper()
			status := http.StatusOK
			if method == "POST" && path == notesURL {
				status = http.StatusCreated
			}
			w := workspaceHTTP(t, h, workspaceRequest(method, path, token, body), status)
			assertPolicyResponse(t, w, status)
			return w
		}
	}
	var requests atomic.Int32
	page := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}))
	defer page.Close()

	src, dst := open(), open()
	src("POST", notesURL, plainNote)
	body := fmt.Sprintf(`{"title":"Статья","tags":["Книги","日本語"],"content":"  **Текст**\r\n\n例  \n","links":[{"url":%q,"description":"Автор"}]}`, page.URL)
	src("POST", notesURL, body)
	file := src("GET", exportURL, "")
	empty := dst("GET", exportURL, "")
	if got := readPolicyResponse[struct{ Notes []any }](t, empty); got.Notes == nil || len(got.Notes) != 0 {
		t.Fatal("expected an empty notes array")
	}
	result := dst("POST", importURL, file.Body.String())
	if readPolicyResponse[struct{ Imported int }](t, result).Imported != 2 {
		t.Fatal("expected two imported notes")
	}
	again := dst("GET", exportURL, "")
	if !reflect.DeepEqual(readPolicyResponse[any](t, file), readPolicyResponse[any](t, again)) {
		t.Fatal("the transferred notes changed")
	}
	if requests.Load() != 0 {
		t.Fatal("transfer fetched a linked page")
	}
}

func TestKnowledgeImportInvalidFileIsAtomic(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	existing := readPolicyResponse[noteResponse](t, f.expect(t, 201, "POST", notesURL, plainNote))
	before := f.expect(t, 200, "GET", exportURL, "").Body.String()
	check := func(body string, index int) {
		t.Helper()
		w := f.expect(t, 400, "POST", importURL, body)
		reason := readPolicyResponse[struct {
			Note  int
			Error string
		}](t, w)
		if reason.Note != index || reason.Error == "" || strings.Contains(w.Body.String(), "private-marker") {
			t.Fatalf("expected a safe explanation for note %d", index)
		}
		if f.expect(t, 200, "GET", exportURL, "").Body.String() != before {
			t.Fatal("invalid import changed the catalog")
		}
	}
	for _, file := range []string{
		`{"version":1,"notes":[` + plainNote + `,`,
		before + "{}",
		`{"version":2,"notes":[]}`,
		`{"version":1,"notes":null}`,
		`{"version":1,"notes":[],"notes":[]}`,
		`{"version":1,"notes":[],"proposals":[]}`,
	} {
		check(file, 0)
	}
	for _, invalid := range []string{
		`{"title":" ","content":"","tags":[],"links":[]}`,
		`{"title":"A","content":"\ud800","tags":[],"links":[]}`,
		`{"title":"A","content":"","tags":["a","a"],"links":[]}`,
		`{"title":"A","content":"","tags":[],"links":[],"session":"private-marker"}`,
		`{"title":"A","title":"B","content":"","tags":[],"links":[]}`,
		`{"title":"A","content":"","tags":[],"links":[{"url":"https://example.invalid"}]}`,
		`{"title":"A","content":"","tags":[],"links":[{"url":"https://user@example.invalid","description":"private-marker"}]}`,
		`{"title":"A","content":"","tags":[],"links":[{"url":"private-marker","url":"https://example.invalid","description":"A"}]}`,
	} {
		check(`{"version":1,"notes":[`+plainNote+","+invalid+`]}`, 2)
	}
	path := fmt.Sprintf("%s/%d", notesURL, existing.ID)
	if got := readPolicyResponse[noteResponse](t, f.expect(t, 200, "GET", path, "")); !reflect.DeepEqual(got, existing) {
		t.Fatal("failed import replaced the original note")
	}
}

func TestKnowledgeTransferBlocksCredentialsWithoutEchoingThem(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	assertBlocked := func(w *httptest.ResponseRecorder, index int) {
		t.Helper()
		if w.Header().Get("Content-Disposition") != "" || strings.Contains(w.Body.String(), "private-marker") || strings.Contains(w.Body.String(), "bluebell") ||
			readPolicyResponse[struct{ Note int }](t, w).Note != index {
			t.Fatal("expected only a safe diagnostic identifying the blocked note")
		}
	}
	const marked = `{"title":"A","content":"Authorization: Bearer private-marker-123456","tags":[],"links":[]}`
	const link = `{"title":"B","content":"","tags":[],"links":[{"url":"https://example.invalid/?access_token=private-marker-123456","description":"Example"}]}`
	const short = `{"title":"B","content":"","tags":[],"links":[{"url":"https://example.invalid/?p%61ssword=bluebell","description":"Example"}]}`
	const device = `{"title":"B","content":"device_code=bluebell","tags":[],"links":[]}`
	for _, invalid := range []string{marked, link, short, device} {
		if w := f.expect(t, 400, "POST", notesURL, invalid); strings.Contains(w.Body.String(), "bluebell") || strings.Contains(w.Body.String(), "private-marker") {
			t.Fatal("private note echoed")
		}
		assertBlocked(f.expect(t, 422, "POST", importURL, `{"version":1,"notes":[`+plainNote+","+invalid+`]}`), 2)
	}
	if got := readPolicyResponse[struct{ Notes []any }](t, f.expect(t, 200, "GET", exportURL, "")); len(got.Notes) != 0 {
		t.Fatal("blocked import added notes")
	}
	// Simulate data saved before write-time checks were introduced.
	f.exec(t, `INSERT INTO public.knowledge_notes (title, tags, content, links)
		VALUES ('B', '{}', 'device_code=bluebell', '[]')`)
	var id int64
	if err := f.pg.QueryRow("SELECT id FROM public.knowledge_notes WHERE title='B'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	if w := f.expect(t, 200, "GET", fmt.Sprintf("%s/%d", notesURL, id), ""); strings.Contains(w.Body.String(), "bluebell") {
		t.Fatal("exposed legacy note on reopen")
	}
	f.expect(t, 201, "POST", notesURL, plainNote)
	assertBlocked(f.expect(t, 422, "GET", exportURL, ""), 2)
}

func TestKnowledgeImportEnforcesSingleNoteLimit(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	large := `{"title":"A","content":"` + strings.Repeat("x", 2<<20) + `","tags":[],"links":[]}`
	w := f.expect(t, 413, "POST", importURL, `{"version":1,"notes":[`+plainNote+","+large+`]}`)
	if readPolicyResponse[struct{ Note int }](t, w).Note != 2 {
		t.Fatal("expected the oversized note to be identified")
	}
	if got := readPolicyResponse[struct{ Notes []any }](t, f.expect(t, 200, "GET", exportURL, "")); len(got.Notes) != 0 {
		t.Fatal("oversized import reached the catalog")
	}
}

func TestKnowledgeImportRollsBackOnStorageFailure(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	f.expect(t, 201, "POST", notesURL, `{"title":"Existing","content":"Original","tags":[],"links":[]}`)
	before := f.expect(t, 200, "GET", exportURL, "").Body.String()
	// Force the second insertion to fail in this disposable database, even
	// though both notes are valid and pass file validation.
	f.exec(t, "CREATE UNIQUE INDEX one_title ON public.knowledge_notes (title)")
	file := `{"version":1,"notes":[` + plainNote + "," + plainNote + `]}`
	f.expect(t, 503, "POST", importURL, file)
	if f.expect(t, 200, "GET", exportURL, "").Body.String() != before {
		t.Fatal("a partial import survived the database error")
	}
	f.exec(t, "DROP INDEX public.one_title")
	f.expect(t, 200, "POST", importURL, file)
	got := readPolicyResponse[struct{ Notes []noteResponse }](t, f.expect(t, 200, "GET", exportURL, ""))
	if len(got.Notes) != 3 || got.Notes[2].Content != "Original" || got.Notes[0].Title != "Вторая" || got.Notes[1].Title != "Вторая" {
		t.Fatal("import should add both records without replacing existing notes")
	}
}

func TestKnowledgeTransferRequiresLiveOperator(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	file := `{"version":1,"notes":[` + plainNote + `]}`
	assertPolicyResponse(t, f.request("GET", exportURL, "", "", nil), 401)
	assertPolicyResponse(t, f.request("POST", importURL, "", file, nil), 401)
	f.expect(t, 400, "GET", exportURL+"?company_id=1", "")
	f.expect(t, 400, "POST", importURL+"?company_id=1", file)
	r := httptest.NewRequest("POST", importURL, nil)
	r.Header.Set("Authorization", "Bearer "+f.token)
	r.Body = bodyWithAction(file, func() {
		f.exec(t, "UPDATE public.user_sessions SET revoked_at=now()")
	})
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	assertPolicyResponse(t, w, 401)
	f.expect(t, 401, "GET", exportURL, "")
	f.token = f.login(t, artexUsername)
	if got := readPolicyResponse[struct{ Notes []any }](t, f.expect(t, 200, "GET", exportURL, "")); len(got.Notes) != 0 {
		t.Fatal("an unauthorized upload reached the catalog")
	}
}

func TestKnowledgeExportNeverReturnsAnOversizedImport(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	// A database can outgrow the file limit even with individually valid notes.
	f.exec(t, `INSERT INTO public.knowledge_notes (title, tags, content, links)
		SELECT 'Note ' || n, '{}', repeat('x', 1048576), '[]' FROM generate_series(1, 32) n`)
	w := f.expect(t, 413, "GET", exportURL, "")
	if w.Header().Get("Content-Disposition") != "" || w.Body.Len() > 1024 {
		t.Fatal("sent a partial or non-importable attachment")
	}
}

func TestKnowledgeExportChecksEncodedNoteSize(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	// U+2028 is three bytes in the original request but six when escaped
	// by encoding/json. Do not issue a file the importer would refuse.
	body := `{"title":"A","content":"` + strings.Repeat("\u2028", 350000) + `","tags":[],"links":[]}`
	f.expect(t, 201, "POST", notesURL, body)
	w := f.expect(t, 413, "GET", exportURL, "")
	if w.Header().Get("Content-Disposition") != "" || readPolicyResponse[struct{ Note int }](t, w).Note != 1 {
		t.Fatal("expected an indexed size error rather than a download")
	}
}

func TestKnowledgeTransferAllowsOrdinaryHeadings(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	const heading = `{"title":"Notes","content":"## Session: Review","tags":[],"links":[]}`
	f.expect(t, 201, "POST", proposalsURL, heading)
	f.expect(t, 201, "POST", notesURL, heading)
	f.expect(t, 201, "POST", notesURL, `{"title":"Guide","content":"# Basic instructions","tags":[],"links":[]}`)
	file := f.expect(t, 200, "GET", exportURL, "")
	f.expect(t, 200, "POST", importURL, file.Body.String())
}

func TestKnowledgeRejectsDuplicateLinkFieldsOnWrite(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	const ambiguous = `"title":"A","content":"","tags":[],"links":[{"url":"https://example.invalid","description":"A","description":"B"}]`
	f.expect(t, 400, "POST", notesURL, "{"+ambiguous+"}")
	n := readPolicyResponse[noteResponse](t, f.expect(t, 201, "POST", notesURL, plainNote))
	path := fmt.Sprintf("%s/%d", notesURL, n.ID)
	f.expect(t, 400, "PUT", path, fmt.Sprintf(`{%s,"expected_updated_at":%q}`, ambiguous, n.UpdatedAt))
	if got := readPolicyResponse[noteResponse](t, f.expect(t, 200, "GET", path, "")); !reflect.DeepEqual(got, n) {
		t.Fatal("ambiguous link fields changed the saved note")
	}
}
