package server

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

type templateResponse struct {
	CompanyID int64  `json:"company_id"`
	Revision  int64  `json:"revision"`
	Selected  string `json:"selected"`
	Universal string `json:"universal"`
	Platform  string `json:"platform"`
	Custom    string `json:"custom"`
}

func templatesPath(company int64) string {
	return fmt.Sprintf("/api/companies/%d/report-templates", company)
}

func TestReportTemplatesPreview(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	for _, id := range []int64{f.company, f.other} {
		got := readPolicyResponse[templateResponse](t, f.expect(t, 200, "GET", templatesPath(id), ""))
		if got.CompanyID != id || got.Revision != 0 || got.Selected != "universal" || got.Custom != "" ||
			!strings.Contains(got.Universal, "## Описание") || !strings.Contains(got.Platform, "## Сводка") ||
			strings.Count(got.Universal, "{{report}}") != 1 || strings.Count(got.Platform, "{{report}}") != 1 {
			t.Fatalf("unexpected template preview: %+v", got)
		}
		if rows := readPolicyResponse[[]reportResponse](t, f.expect(t, 200, "GET", reportsPath(id), "")); len(rows) != 0 {
			t.Fatal("preview created a document")
		}
	}
}

func TestReportTemplatesProgramChoice(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	a, b := templatesPath(f.company), templatesPath(f.other)
	read := func(path string) templateResponse {
		t.Helper()
		return readPolicyResponse[templateResponse](t, f.expect(t, 200, "GET", path, ""))
	}
	const custom = "## Только для А\r\n\r\n{{report}}\n\n## Замечания  \n"
	const save = `{"expected_revision":0,"selected":"custom","custom":"## Только для А\r\n\r\n{{report}}\n\n## Замечания  \n"}`
	want := read(a)
	want.Selected, want.Custom, want.Revision = "custom", custom, 1
	if got := readPolicyResponse[templateResponse](t, f.expect(t, 200, "PUT", a, save)); got != want {
		t.Fatalf("saved template: %+v", got)
	}
	f.expect(t, 409, "PUT", a, `{"expected_revision":0,"selected":"platform","custom":""}`)
	f.expect(t, 409, "PUT", b, `{"expected_revision":1,"selected":"universal","custom":""}`)
	if got := read(b); got.CompanyID != f.other || got.Selected != "universal" || got.Custom != "" ||
		got.Revision != 0 || got.Platform != want.Platform || got.Universal != want.Universal {
		t.Fatalf("unexpected templates in B: %+v", got)
	}
	for _, body := range []string{
		`{"expected_revision":1,"selected":"custom","custom":"   "}`,
		`{"expected_revision":1,"selected":"custom","custom":"{{report}}{{report}}"}`,
		`{"expected_revision":1,"selected":"other","custom":"x"}`,
		`{"expected_revision":1,"selected":"platform","custom":"x","company_id":2}`,
		`{"expected_revision":1,"selected":"platform","custom":"x","status":"ready"}`,
		`{"expected_revision":1,"selected":"platform","custom":"x","universal":"y"}`,
		`{"expected_revision":1,"selected":"platform","custom":"\ud800"}`,
		`{"expected_revision":1,"selected":"platform","custom":null}`,
		`{"selected":"platform","custom":""}`,
	} {
		f.expect(t, 400, "PUT", a, body)
	}
	if got := read(a); got != want {
		t.Fatalf("choice changed on rejected write: %+v", got)
	}
	if rows := readPolicyResponse[[]reportResponse](t, f.expect(t, 200, "GET", reportsPath(f.company), "")); len(rows) != 0 {
		t.Fatal("saving a template created a report")
	}
	assertPolicyResponse(t, f.request("GET", a, "", "", nil), 401)
	assertPolicyResponse(t, f.request("PUT", a, "", save, nil), 401)
	f.exec(t, "UPDATE public.user_sessions SET revoked_at=now()")
	f.expect(t, 401, "GET", a, "")
	f.expect(t, 401, "PUT", a, save)
}

// Deliver only fixture text through the existing agent Markdown writer.
// No running task, model, tools or network access are required.
func agentDocument(t *testing.T, f *policyHTTPFixture, companyID int64, legacyIDs ...int64) func(string) {
	t.Helper()
	task, err := f.pg.CreateTaskWithOptions("Local document fixture", "Local Markdown", db.TaskCreateOptions{CompanyIDs: legacyIDs})
	if err != nil {
		t.Fatal(err)
	}
	if companyID > 0 {
		f.exec(t, "UPDATE public.tasks SET company_id=$2 WHERE id=$1", task.ID, companyID)
	}
	record, err := f.pg.Exploration(task.ExplorationID).RecordFinding(t.Context(), db.RecordFindingInput{
		TaskID: task.ID, VulnClass: "test", Severity: "low", Summary: "Document fixture", Worker: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	return func(markdown string) {
		t.Helper()
		if n, err := f.pg.SetFindingReportVersionByNodeID(t.Context(), record.NodeID, markdown, nil); err != nil || n != 1 {
			t.Fatalf("saving agent text: affected=%d, err=%v", n, err)
		}
	}
}

func newestReport(t *testing.T, f *policyHTTPFixture, companyID int64) reportResponse {
	t.Helper()
	base := reportsPath(companyID)
	rows := readPolicyResponse[[]reportResponse](t, f.expect(t, 200, "GET", base, ""))
	if len(rows) == 0 {
		t.Fatal("no local draft for the agent document")
	}
	path := fmt.Sprintf("%s/%d", base, rows[0].ID)
	return readPolicyResponse[reportResponse](t, f.expect(t, 200, "GET", path, ""))
}

func TestReportTemplatesAgentSnapshots(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	base := templatesPath(f.company)
	const text = "  Пример по-русски\r\n\nТекст {{report}}.  \n"
	var drafts []reportResponse
	check := func(want string) {
		t.Helper()
		agentDocument(t, f, f.company)(text)
		got := newestReport(t, f, f.company)
		if got.Markdown != want || got.Status != "draft" || got.Revision != 1 || got.CompanyID != f.company {
			t.Fatalf("agent draft: %+v; want Markdown %q", got, want)
		}
		drafts = append(drafts, got)
	}
	check("## Описание\n\n" + text + "\n\n## Результат\n\n## Приложения\n")
	f.expect(t, 200, "PUT", base, `{"expected_revision":0,"selected":"platform","custom":""}`)
	check("## Сводка\n\n" + text + "\n\n## Шаги для воспроизведения\n\n## Влияние\n\n## Дополнительные материалы\n")
	f.expect(t, 200, "PUT", base, `{"expected_revision":1,"selected":"custom","custom":"# Отчёт А\r\n{{report}}\n## Приложение"}`)
	check("# Отчёт А\r\n" + text + "\n## Приложение")
	f.expect(t, 200, "PUT", base, `{"expected_revision":2,"selected":"custom","custom":"## Новый раздел"}`)
	check("## Новый раздел\n\n" + text)
	for _, want := range drafts {
		path := fmt.Sprintf("%s/%d", reportsPath(f.company), want.ID)
		if got := readPolicyResponse[reportResponse](t, f.expect(t, 200, "GET", path, "")); got != want {
			t.Fatal("a later template edit changed an existing report")
		}
	}
	agentDocument(t, f, f.other)("Текст Б")
	if got := newestReport(t, f, f.other); got.Markdown != "## Описание\n\nТекст Б\n\n## Результат\n\n## Приложения\n" {
		t.Fatal("program B used program A's template")
	}
}

func TestReportTemplatesOnlyAgentCreatesDraft(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	for _, body := range []string{
		`{"markdown":"Текст оператора"}`,
		`{"markdown":"Текст оператора","source":"agent"}`,
	} {
		f.expect(t, 405, "POST", reportsPath(f.company), body)
	}
	agentDocument(t, f, 0)("Без владельца")
	agentDocument(t, f, 0, f.company)("Единственная устаревшая связь")
	agentDocument(t, f, f.company, f.other)("Несовместимые владельцы")
	agentDocument(t, f, f.company)(" \n ")
	for _, owner := range []int64{f.company, f.other} {
		if got := readPolicyResponse[[]reportResponse](t, f.expect(t, 200, "GET", reportsPath(owner), "")); len(got) != 0 {
			t.Fatal("only non-empty agent text with one explicit owner can create a Draft")
		}
	}
}

// Editor fixtures need an exact, unwrapped body, including trailing spaces.
func plainAgentDraft(t *testing.T, f *policyHTTPFixture, companyID int64, markdown string) reportResponse {
	t.Helper()
	path := templatesPath(companyID)
	settings := readPolicyResponse[templateResponse](t, f.expect(t, 200, "GET", path, ""))
	if settings.Revision == 0 {
		f.expect(t, 200, "PUT", path, `{"expected_revision":0,"selected":"custom","custom":"{{report}}"}`)
	}
	agentDocument(t, f, companyID)(markdown)
	return newestReport(t, f, companyID)
}

func TestReportTemplatesProtectLocalMarkdown(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	const body = "## Резюме\r\nAuthorization: Bearer synthetic-123-fixture\r\n\nТекст\n"
	agentDocument(t, f, f.company)(body)
	if got := newestReport(t, f, f.company); strings.Contains(got.Markdown, "synthetic-123-fixture") ||
		!strings.Contains(got.Markdown, "## Резюме\r\n") || !strings.Contains(got.Markdown, "Текст\n") {
		t.Fatal("snapshot must redact credentials without losing surrounding Markdown")
	}
	f.expect(t, 400, "PUT", templatesPath(f.company),
		`{"expected_revision":0,"selected":"custom","custom":"Authorization: Bearer synthetic-123-fixture"}`)
}

func TestReportTemplatesPreserveSectionsAfterAgentCode(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	for _, sample := range []struct{ text, want string }{
		{"~~~text\nСтрока", "~~~text\nСтрока\n~~~"},
		{"````text\n```\nСтрока", "````text\n```\nСтрока\n````"},
		{"```\nСтрока\n```", "```\nСтрока\n```"},
	} {
		agentDocument(t, f, f.company)(sample.text)
		if got := newestReport(t, f, f.company); got.Markdown != "## Описание\n\n"+sample.want+"\n\n## Результат\n\n## Приложения\n" {
			t.Fatal("the end of an agent code block must not hide later template headings")
		}
	}
}

func TestReportTemplatesRestoredSourceKeepsOriginalDraft(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	deliver := agentDocument(t, f, f.company)
	deliver("Первый текст")
	original := newestReport(t, f, f.company)
	// Archive/restore removes the source row then restores its original ID.
	f.exec(t, `
CREATE TEMP TABLE saved_source ON COMMIT DROP AS SELECT * FROM public.findings;
DELETE FROM public.findings;
INSERT INTO public.findings SELECT * FROM saved_source`)
	deliver("Второй текст")
	if got := newestReport(t, f, f.company); got != original {
		t.Fatal("restoring and retrying an agent document created another draft")
	}
}
