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
	created := plainAgentDraft(t, f, f.company, first)
	if created.ID <= 0 || created.CompanyID != f.company || created.Markdown != first ||
		created.Status != "draft" || created.Revision != 1 {
		t.Fatal("expected a local draft of the original Markdown")
	}
	path := fmt.Sprintf("%s/%d", base, created.ID)
	other := fmt.Sprintf("/api/companies/%d/reports/%d", f.other, created.ID)
	f.expect(t, 404, "PUT", other, body("Неверная программа", 1))
	saved := readPolicyResponse[reportResponse](t, f.expect(t, 200, "PUT", path, body(text, 1)))
	want := created
	want.Markdown, want.Revision = text, 2
	if saved != want {
		t.Fatal("save changed the document identity, state or formatting")
	}
	f.expect(t, 409, "PUT", path, body("Старая редакция", 1))
	f.expect(t, 404, "GET", other, "")
	if got := readPolicyResponse[reportResponse](t, f.expect(t, 200, "GET", path, "")); got != want {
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
	deliver := agentDocument(t, f, f.company)
	const text = "# Введение\n"
	deliver(text)
	first := newestReport(t, f, f.company)
	deliver(text)
	if got := newestReport(t, f, f.company); got != first {
		t.Fatal("retrying the same delivery returned a different draft")
	}

	path := fmt.Sprintf("%s/%d", reportsPath(f.company), first.ID)
	f.expect(t, 200, "PUT", path, `{"expected_revision":1,"markdown":"Проверенный текст"}`)
	ready := readPolicyResponse[reportResponse](t, f.expect(t, 200, "POST", path+"/ready", `{"expected_revision":2}`))
	f.expect(t, 200, "PUT", templatesPath(f.company), `{"expected_revision":0,"selected":"platform","custom":""}`)
	deliver("Другой текст агента")
	if got := newestReport(t, f, f.company); got != ready || got.Status != "ready" || got.Markdown != "Проверенный текст" {
		t.Fatal("a later delivery changed an operator-reviewed report")
	}
	rows := readPolicyResponse[[]db.ReportMetadata](t, f.expect(t, 200, "GET", reportsPath(f.company), ""))
	if len(rows) != 1 || rows[0].ID != first.ID {
		t.Fatal("one source document must leave exactly one draft")
	}
}
