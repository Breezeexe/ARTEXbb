package server

import (
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"testing"
)

type documentResponse struct {
	ID        int64  `json:"id"`
	CompanyID int64  `json:"company_id"`
	Title     string `json:"title"`
	Revision  int64  `json:"revision"`
	Markdown  string `json:"markdown"`
}

func documentsPath(companyID int64) string {
	return fmt.Sprintf("/api/programs/%d/documents", companyID)
}

const firstDocument = `{"title":"Заметки","markdown":"  # Пример\r\n\n[ссылка](https://example.invalid/a?b=1&c=2)  \r\n"}`

func TestProgramDocumentLocalWorkspace(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	// No AI provider or workers: only the workspace session and local database.
	start := func() http.Handler {
		s := &Server{m: &Manager{pg: f.pg}}
		WithLocalWorkspace(netip.MustParseAddr("172.29.0.1"))(s)
		return s.Handler()
	}
	h := start()
	token := openWorkspace(t, h)
	base := documentsPath(f.company)
	w := workspaceHTTP(t, h, workspaceRequest("POST", base, token, firstDocument), 201)
	assertPolicyResponse(t, w, 201)
	created := readPolicyResponse[documentResponse](t, w)
	if created.ID <= 0 || created.CompanyID != f.company || created.Revision != 1 || created.Title != "Заметки" ||
		created.Markdown != "  # Пример\r\n\n[ссылка](https://example.invalid/a?b=1&c=2)  \r\n" {
		t.Fatal("document not stored exactly as submitted under its program")
	}

	h = start()
	token = openWorkspace(t, h)
	path := fmt.Sprintf("%s/%d", base, created.ID)
	reopen := workspaceHTTP(t, h, workspaceRequest("GET", path, token, ""), 200)
	if got := readPolicyResponse[documentResponse](t, reopen); got != created {
		t.Fatal("reopening in a new local session changed the document")
	}

	other := documentsPath(f.other)
	const secondDocument = `{"title":"Материалы B","markdown":"Текст только для программы B"}`
	w = workspaceHTTP(t, h, workspaceRequest("POST", other, token, secondDocument), 201)
	second := readPolicyResponse[documentResponse](t, w)
	if second.ID <= 0 || second.ID == created.ID || second.CompanyID != f.other || second.Revision != 1 ||
		second.Title != "Материалы B" || second.Markdown != "Текст только для программы B" {
		t.Fatal("second document not stored under the other program")
	}

	for _, check := range []struct {
		doc        documentResponse
		foreign    string
		bodyMarker string
	}{
		{created, other, "Пример"},
		{second, base, second.Markdown},
	} {
		path := fmt.Sprintf("%s/%d", check.foreign, check.doc.ID)
		edit := fmt.Sprintf(`{"title":"Перезапись","markdown":"Новая запись","expected_revision":%d}`, check.doc.Revision)
		write := workspaceRequest("PUT", path, token, edit)
		write.Header.Set("Content-Type", "application/json")
		for _, request := range []*http.Request{
			workspaceRequest("GET", path, token, ""),
			workspaceRequest("GET", path+"/download", token, ""),
			write,
		} {
			w := workspaceHTTP(t, h, request, 404)
			assertPolicyResponse(t, w, 404)
			if w.Header().Get("Content-Disposition") != "" || strings.HasPrefix(w.Header().Get("Content-Type"), "text/markdown") ||
				strings.Contains(w.Body.String(), check.doc.Title) || strings.Contains(w.Body.String(), check.bodyMarker) {
				t.Fatalf("%s %s disclosed a foreign document", request.Method, request.URL.Path)
			}
		}
	}

	for _, original := range []documentResponse{created, second} {
		base := documentsPath(original.CompanyID)
		path := fmt.Sprintf("%s/%d", base, original.ID)
		w := workspaceHTTP(t, h, workspaceRequest("GET", path, token, ""), 200)
		if got := readPolicyResponse[documentResponse](t, w); got != original {
			t.Fatalf("cross-program access changed document %d", original.ID)
		}
		w = workspaceHTTP(t, h, workspaceRequest("GET", path+"/download", token, ""), 200)
		if w.Body.String() != original.Markdown || w.Header().Get("Content-Disposition") == "" {
			t.Fatalf("owner download did not return document %d as an attachment", original.ID)
		}
		w = workspaceHTTP(t, h, workspaceRequest("GET", base, token, ""), 200)
		rows := readPolicyResponse[[]documentResponse](t, w)
		summary := original
		summary.Markdown = ""
		if len(rows) != 1 || rows[0] != summary {
			t.Fatalf("program %d list did not contain exactly its own document", original.CompanyID)
		}
	}
}

func TestProgramDocumentSaveAndDownload(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	base := documentsPath(f.company)
	created := readPolicyResponse[documentResponse](t, f.expect(t, 201, "POST", base, firstDocument))
	path := fmt.Sprintf("%s/%d", base, created.ID)
	// Historical catalog labels are ordinary text in local operator documents.
	const edit = `{"title":"Вторая версия","markdown":"\n# Привет!\r\nАрхив: edr-bypass-re\r[Ссылка](https://example.invalid/путь)  \n","expected_revision":1}`
	updated := readPolicyResponse[documentResponse](t, f.expect(t, 200, "PUT", path, edit))
	if updated.ID != created.ID || updated.CompanyID != f.company || updated.Title != "Вторая версия" ||
		updated.Revision != 2 || updated.Markdown != "\n# Привет!\r\nАрхив: edr-bypass-re\r[Ссылка](https://example.invalid/путь)  \n" {
		t.Fatal("save changed the document identity, owner or text")
	}
	rows := readPolicyResponse[[]documentResponse](t, f.expect(t, 200, "GET", base, ""))
	summary := updated
	summary.Markdown = ""
	if len(rows) != 1 || rows[0] != summary {
		t.Fatal("expected a single document with current metadata, no body")
	}
	download := f.expect(t, 200, "GET", path+"/download", "")
	if download.Header().Get("Content-Type") != "text/markdown; charset=utf-8" ||
		download.Header().Get("Content-Disposition") != fmt.Sprintf(`attachment; filename="document-%d.md"`, created.ID) ||
		download.Body.String() != updated.Markdown {
		t.Fatal("expected the saved Markdown as a byte-exact attachment")
	}
	f.expect(t, 409, "PUT", path, edit)
	if got := readPolicyResponse[documentResponse](t, f.expect(t, 200, "GET", path, "")); got != updated {
		t.Fatal("view, download or stale write changed the saved document")
	}
}

func createDocumentHistory(t *testing.T, f *policyHTTPFixture) (path string, first, second, third documentResponse) {
	t.Helper()
	base := documentsPath(f.company)
	first = readPolicyResponse[documentResponse](t, f.expect(t, 201, "POST", base, firstDocument))
	path = fmt.Sprintf("%s/%d", base, first.ID)
	second = readPolicyResponse[documentResponse](t, f.expect(t, 200, "PUT", path,
		`{"title":"Уточнение","markdown":"# Заметки\n\n- Вторая редакция\n","expected_revision":1}`))
	third = readPolicyResponse[documentResponse](t, f.expect(t, 200, "PUT", path,
		`{"title":"Итог","markdown":"# Заметки\n\n- Третья редакция\n","expected_revision":2}`))
	return path, first, second, third
}

func TestProgramDocumentReadRevisions(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	path, first, second, third := createDocumentHistory(t, f)

	for _, want := range []documentResponse{first, second, third} {
		url := fmt.Sprintf("%s/revisions/%d", path, want.Revision)
		if got := readPolicyResponse[documentResponse](t, f.expect(t, 200, "GET", url, "")); got != want {
			t.Fatalf("revision %d = %+v, want %+v", want.Revision, got, want)
		}
	}
	if got := readPolicyResponse[documentResponse](t, f.expect(t, 200, "GET", path, "")); got != third {
		t.Fatal("reading revisions changed the current document")
	}
	f.expect(t, 404, "GET", path+"/revisions/4", "")
	for _, invalid := range []string{"0", "-1", "9223372036854775808", "1?company_id=2"} {
		f.expect(t, 400, "GET", path+"/revisions/"+invalid, "")
	}
	foreign := fmt.Sprintf("%s/%d/revisions/1", documentsPath(f.other), first.ID)
	f.expect(t, 404, "GET", foreign, "")
	assertPolicyResponse(t, f.request("GET", path+"/revisions/1", "", "", nil), 401)
}

func TestProgramDocumentRestoreRevision(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	base := documentsPath(f.company)
	path, first, second, third := createDocumentHistory(t, f)
	restore := path + "/revisions/1/restore"
	const expected = `{"expected_revision":3}`

	f.expect(t, 400, "POST", path+"/revisions/3/restore", expected)
	f.expect(t, 404, "GET", path+"/revisions/4", "")
	f.expect(t, 409, "POST", restore, `{"expected_revision":2}`)
	f.expect(t, 409, "POST", path+"/revisions/2/restore", `{"expected_revision":2}`)
	for _, invalid := range []string{
		`{}`, `{"expected_revision":null}`, `{"expected_revision":0}`,
		`{"expected_revision":3,"expected_revision":2}`, `{"expected_revision":3,"markdown":"подмена"}`,
		`{"expected_revision":3,"document_id":1}`, `{"expected_revision":3,"company_id":1}`,
	} {
		f.expect(t, 400, "POST", restore, invalid)
	}
	f.expect(t, 400, "POST", path+"/revisions/0/restore", expected)
	f.expect(t, 404, "POST", path+"/revisions/4/restore", `{"expected_revision":4}`)
	foreign := fmt.Sprintf("%s/%d/revisions/1/restore", documentsPath(f.other), first.ID)
	w := f.expect(t, 404, "POST", foreign, expected)
	if strings.Contains(w.Body.String(), "Заметки") || strings.Contains(w.Body.String(), "Пример") {
		t.Fatal("foreign restore disclosed the source revision")
	}
	f.expect(t, 404, "POST", foreign, `{"expected_revision":1}`)
	assertPolicyResponse(t, f.request("POST", restore, "", expected, nil), 401)
	if got := readPolicyResponse[documentResponse](t, f.expect(t, 200, "GET", path, "")); got != third {
		t.Fatal("rejected restore changed the saved document")
	}

	want := first
	want.Revision = 4
	if got := readPolicyResponse[documentResponse](t, f.expect(t, 200, "POST", restore, expected)); got != want {
		t.Fatalf("restore = %+v, want %+v", got, want)
	}
	f.expect(t, 409, "POST", restore, expected)
	reopened := f.request("GET", path, f.login(t, artexUsername), "", nil)
	assertPolicyResponse(t, reopened, 200)
	if got := readPolicyResponse[documentResponse](t, reopened); got != want {
		t.Fatal("reopening did not retrieve the restored document")
	}
	for _, historical := range []documentResponse{first, second, third, want} {
		url := fmt.Sprintf("%s/revisions/%d", path, historical.Revision)
		if got := readPolicyResponse[documentResponse](t, f.expect(t, 200, "GET", url, "")); got != historical {
			t.Fatalf("restore changed or lost revision %d", historical.Revision)
		}
	}
	if got := f.expect(t, 200, "GET", path+"/download", "").Body.String(); got != first.Markdown {
		t.Fatal("download did not preserve the exact restored Markdown")
	}
	rows := readPolicyResponse[[]documentResponse](t, f.expect(t, 200, "GET", base, ""))
	summary := want
	summary.Markdown = ""
	if len(rows) != 1 || rows[0] != summary {
		t.Fatal("restore did not keep one stable identity in the program")
	}

	// Revision numbers are local to the document, not lookup keys on their own.
	for _, company := range []int64{f.company, f.other} {
		neighbor := readPolicyResponse[documentResponse](t, f.expect(t, 201, "POST", documentsPath(company),
			`{"title":"Другой документ","markdown":"Другой текст"}`))
		url := fmt.Sprintf("%s/%d", documentsPath(company), neighbor.ID)
		f.expect(t, 404, "GET", url+"/revisions/2", "")
		f.expect(t, 404, "POST", url+"/revisions/2/restore", `{"expected_revision":1}`)
		if got := readPolicyResponse[documentResponse](t, f.expect(t, 200, "GET", url, "")); got != neighbor {
			t.Fatal("foreign revision changed a different document")
		}
	}
}

func TestProgramDocumentIsolation(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	base := documentsPath(f.company)
	other := documentsPath(f.other)
	doc := readPolicyResponse[documentResponse](t, f.expect(t, 201, "POST", base, firstDocument))
	path := fmt.Sprintf("%s/%d", base, doc.ID)
	foreign := fmt.Sprintf("%s/%d", other, doc.ID)
	if rows := readPolicyResponse[[]documentResponse](t, f.expect(t, 200, "GET", other, "")); rows == nil || len(rows) != 0 {
		t.Fatal("foreign document appeared in an empty program")
	}
	second := readPolicyResponse[documentResponse](t, f.expect(t, 201, "POST", other, `{"title":"B","markdown":"другая программа"}`))
	for _, suffix := range []string{"", "/download"} {
		w := f.expect(t, 404, "GET", foreign+suffix, "")
		if w.Header().Get("Content-Disposition") != "" || strings.Contains(w.Body.String(), "Пример") {
			t.Fatal("foreign document content or attachment disclosed")
		}
	}
	f.expect(t, 404, "PUT", foreign, `{"title":"B","markdown":"changed","expected_revision":1}`)
	for _, original := range []documentResponse{doc, second} {
		url := fmt.Sprintf("%s/%d", documentsPath(original.CompanyID), original.ID)
		if got := readPolicyResponse[documentResponse](t, f.expect(t, 200, "GET", url, "")); got != original {
			t.Fatal("cross-program access changed a document")
		}
	}
	f.expect(t, 404, "GET", documentsPath(f.other+1000), "")
	f.expect(t, 404, "POST", documentsPath(f.other+1000), firstDocument)
	f.expect(t, 400, "GET", "/api/programs/9223372036854775808/documents", "")
	for _, url := range []string{base, path, path + "/download"} {
		assertPolicyResponse(t, f.request("GET", url, "", "", nil), 401)
	}
	if ok, err := f.pg.RevokeSession(tokenJTI(t, f.s, f.token)); err != nil || !ok {
		t.Fatalf("revoke local session: %v", err)
	}
	f.expect(t, 401, "GET", path+"/download", "")
	f.expect(t, 401, "POST", base, firstDocument)
}

func TestProgramDocumentRejectedSave(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	base := documentsPath(f.company)
	for _, invalid := range []string{
		`{"title":" ","markdown":"test"}`, `{"title":"name"}`, `{"title":"name","markdown":null}`,
		`{"title":"T","markdown":"\u0000"}`, `{"title":"T","markdown":"\ud800"}`,
		`{"title":"T","markdown":"","company_id":1}`, `{"title":"T","title":"B","markdown":""}`,
	} {
		f.expect(t, 400, "POST", base, invalid)
	}
	f.expect(t, 413, "POST", base, `{"title":"T","markdown":"`+strings.Repeat("a", maxCompanyMutationBodyBytes)+`"}`)
	if rows := readPolicyResponse[[]documentResponse](t, f.expect(t, 200, "GET", base, "")); len(rows) != 0 {
		t.Fatal("invalid document appeared in the list")
	}
	doc := readPolicyResponse[documentResponse](t, f.expect(t, 201, "POST", base, firstDocument))
	path := fmt.Sprintf("%s/%d", base, doc.ID)
	f.expect(t, 400, "PUT", path, firstDocument)
	f.expect(t, 400, "PUT", path, `{"title":"T","expected_revision":1}`)
	// Break the second write; the head must not advance, and retry must work.
	f.exec(t, "ALTER TABLE public.program_document_revisions ADD CONSTRAINT reject_save CHECK (false) NOT VALID")
	const edit = `{"title":"Retry","expected_revision":1,"markdown":""}`
	f.expect(t, 503, "PUT", path, edit)
	f.exec(t, "ALTER TABLE public.program_document_revisions DROP CONSTRAINT reject_save")
	if got := readPolicyResponse[documentResponse](t, f.expect(t, 200, "GET", path, "")); got != doc {
		t.Fatal("failed save changed the document")
	}
	retry := readPolicyResponse[documentResponse](t, f.expect(t, 200, "PUT", path, edit))
	if retry.ID != doc.ID || retry.Revision != 2 || retry.Markdown != "" {
		t.Fatal("retry must save the intentional empty body on the same document")
	}
}

func TestProgramDocumentProtectedFromLegacyDeletion(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	doc := readPolicyResponse[documentResponse](t, f.expect(t, 201, "POST", documentsPath(f.company), firstDocument))
	path := fmt.Sprintf("%s/%d", documentsPath(f.company), doc.ID)
	legacy, err := signJWT(f.s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	assertPolicyResponse(t, f.request("GET", path, legacy, "", nil), 403)
	remove := f.request("DELETE", fmt.Sprintf("/api/companies/%d", f.company), legacy, confirmProgram(f.company), nil)
	if remove.Code != http.StatusForbidden {
		t.Fatalf("legacy deletion of a program with local documents: got %d, want 403", remove.Code)
	}
	if got := readPolicyResponse[documentResponse](t, f.expect(t, 200, "GET", path, "")); got != doc {
		t.Fatal("legacy deletion changed a protected document")
	}
}
