package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/db"
)

func TestLocalReportDraftMarkdown(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	var requests atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}))
	defer origin.Close()

	body := func(markdown string, revision int64) string {
		t.Helper()
		b, err := json.Marshal(struct {
			Markdown string `json:"markdown"`
			Revision int64  `json:"expected_revision,omitempty"`
		}{markdown, revision})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	const first = "  # Отчёт\r\n\r\n- Первая строка  \n- Вторая строка\n"
	text := first + "\n[Пример](" + origin.URL + ")\r\n![Снимок](" + origin.URL + "/photo)\n\n<script>test()</script>\n"
	base := fmt.Sprintf("/api/companies/%d/reports", f.company)
	created := readPolicyResponse[db.ProgramReport](t, f.expect(t, 201, "POST", base, body(first, 0)))
	if created.ID <= 0 || created.CompanyID != f.company || created.Markdown != first ||
		created.Status != "draft" || created.Revision != 1 {
		t.Fatal("expected a local draft of the original Markdown")
	}
	path := fmt.Sprintf("%s/%d", base, created.ID)
	other := fmt.Sprintf("/api/companies/%d/reports/%d", f.other, created.ID)
	f.expect(t, 404, "PUT", other, body("Неверная программа", 1))
	saved := readPolicyResponse[db.ProgramReport](t, f.expect(t, 200, "PUT", path, body(text, 1)))
	want := created
	want.Markdown, want.Revision = text, 2
	if saved != want {
		t.Fatal("save changed the document identity, state or formatting")
	}
	f.expect(t, 409, "PUT", path, body("Старая редакция", 1))
	f.expect(t, 404, "GET", other, "")
	if got := readPolicyResponse[db.ProgramReport](t, f.expect(t, 200, "GET", path, "")); got != want {
		t.Fatal("reopening after a rejected save did not return the last saved Markdown")
	}
	if rows := readPolicyResponse[[]db.ReportMetadata](t, f.expect(t, 200, "GET", base, "")); len(rows) != 1 || rows[0].ID != want.ID {
		t.Fatal("edits must not create another report")
	}
	if n := requests.Load(); n != 0 {
		t.Fatalf("the API followed links or loaded images %d times", n)
	}
}

func TestLocalReportDraftRetryAfterLostResponse(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	base := fmt.Sprintf("/api/companies/%d/reports", f.company)
	const body = `{"markdown":"# Введение\n"}`
	key := map[string]string{"Idempotency-Key": "f046f1af-729e-41bb-8724-5c66cb1e78ec"}
	post := func(path, text string, status int) db.ProgramReport {
		t.Helper()
		w := f.request("POST", path, f.token, text, key)
		assertPolicyResponse(t, w, status)
		if status != http.StatusCreated {
			return db.ProgramReport{}
		}
		return readPolicyResponse[db.ProgramReport](t, w)
	}
	// The first transaction committed; the editor did not see its response.
	first := post(base, body, 201)
	if retry := post(base, body, 201); first.ID <= 0 || retry != first {
		t.Fatal("retrying the same creation returned a different draft")
	}
	post(base, `{"markdown":"Другая версия"}`, 409)
	other := post(fmt.Sprintf("/api/companies/%d/reports", f.other), body, 201)
	if other.CompanyID != f.other || other.ID == first.ID {
		t.Fatal("a creation key must not resolve a report across programs")
	}
	rows := readPolicyResponse[[]db.ReportMetadata](t, f.expect(t, 200, "GET", base, ""))
	if len(rows) != 1 || rows[0].ID != first.ID {
		t.Fatal("one create intent must leave exactly one draft")
	}
}
