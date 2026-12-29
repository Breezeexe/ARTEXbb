package server

import (
	"fmt"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
)

type revisionResponse struct {
	ID        int64  `json:"id"`
	ReportID  int64  `json:"report_id"`
	CompanyID int64  `json:"company_id"`
	Revision  int64  `json:"revision"`
	Markdown  string `json:"markdown"`
}

func TestProgramReportRevisionRestore(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	path, original := createReport(t, f)
	f.expect(t, 200, "PUT", path, `{"expected_revision":1,"markdown":"Средняя\rредакция\n"}`)
	f.expect(t, 200, "PUT", path, `{"expected_revision":2,"markdown":"Последняя редакция"}`)
	f.expect(t, 200, "POST", path+"/ready", `{"expected_revision":3}`)
	body, headers := uploadBody(t, "notes.txt", "Файл\r\n")
	upload := f.request("POST", path+"/attachments", f.token, body, headers)
	assertPolicyResponse(t, upload, 201)
	file := readPolicyResponse[attachmentResponse](t, upload)

	before := reportHistory(t, f, path)
	if len(before) != 2 {
		t.Fatalf("want two earlier revisions, got %+v", before)
	}
	restore := fmt.Sprintf("%s/revisions/%d/restore", path, before[1].ID)
	want := original
	want.Revision = 4
	if got := readPolicyResponse[reportResponse](t, f.expect(t, 200, "POST", restore, `{"expected_revision":3}`)); got != want {
		t.Fatalf("restore: got %+v, want %+v", got, want)
	}
	f.token = f.login(t, artexUsername)
	if got := readPolicyResponse[reportResponse](t, f.expect(t, 200, "GET", path, "")); got != want {
		t.Fatalf("reopened report: %+v", got)
	}
	rows := readPolicyResponse[[]reportResponse](t, f.expect(t, 200, "GET", reportsPath(f.company), ""))
	if len(rows) != 1 || rows[0].ID != original.ID || rows[0].Status != "draft" {
		t.Fatalf("expected one report in Draft, got %+v", rows)
	}
	checkReportDownload(t, f.expect(t, 200, "GET", fmt.Sprintf("%s/attachments/%d", path, file.ID), ""),
		"notes.txt", "application/octet-stream", "Файл\r\n")
	history := reportHistory(t, f, path)
	if len(history) != 3 || history[0].Revision != 3 || !slices.Equal(history[1:], before) {
		t.Fatalf("restore should archive the old head without rewriting history: %+v", history)
	}
	for i, text := range []string{"Последняя редакция", "Средняя\rредакция\n", original.Markdown} {
		url := fmt.Sprintf("%s/revisions/%d", path, history[i].ID)
		if got := readPolicyResponse[revisionResponse](t, f.expect(t, 200, "GET", url, "")); got.Markdown != text {
			t.Fatalf("reopened revision #%d: %q, want %q", got.Revision, got.Markdown, text)
		}
	}
	// A second restore of the same text is a no-op, even after marking Ready.
	want.Status = "ready"
	f.expect(t, 200, "POST", path+"/ready", `{"expected_revision":4}`)
	if got := readPolicyResponse[reportResponse](t, f.expect(t, 200, "POST", restore, `{"expected_revision":4}`)); got != want {
		t.Fatalf("identical restore changed report: %+v", got)
	}
	if !slices.Equal(history, reportHistory(t, f, path)) {
		t.Fatal("identical restore appended a revision")
	}
}

func reportHistory(t *testing.T, f *policyHTTPFixture, path string) []revisionResponse {
	t.Helper()
	return readPolicyResponse[[]revisionResponse](t, f.expect(t, 200, "GET", path+"/revisions", ""))
}

func TestProgramReportRevisionComparison(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	path, first := createReport(t, f)
	if rows := reportHistory(t, f, path); rows == nil || len(rows) != 0 {
		t.Fatalf("new report history = %+v, want []", rows)
	}
	f.expect(t, 200, "PUT", path, `{"expected_revision":1,"markdown":"[Ссылка](https://example.invalid/)\n "}`)
	f.expect(t, 200, "PUT", path, `{"expected_revision":2,"markdown":"Готово"}`)
	ready := readPolicyResponse[reportResponse](t, f.expect(t, 200, "POST", path+"/ready", `{"expected_revision":3}`))
	rows := reportHistory(t, f, path)
	if len(rows) != 2 || rows[0].ID == rows[1].ID {
		t.Fatalf("want two distinct previous revisions, got %+v", rows)
	}
	for i, text := range []string{"[Ссылка](https://example.invalid/)\n ", first.Markdown} {
		row := rows[i]
		if row.ID <= 0 || row.ReportID != first.ID || row.CompanyID != first.CompanyID ||
			row.Revision != int64(2-i) || row.Markdown != "" {
			t.Fatalf("unexpected revision metadata: %+v", row)
		}
		row.Markdown = text
		url := fmt.Sprintf("%s/revisions/%d", path, row.ID)
		if got := readPolicyResponse[revisionResponse](t, f.expect(t, 200, "GET", url, "")); got != row {
			t.Fatalf("comparison: got %+v, want %+v", got, row)
		}
	}
	// Cancel is read-only: leave the comparison and reopen a fresh session.
	f.token = f.login(t, artexUsername)
	if got := readPolicyResponse[reportResponse](t, f.expect(t, 200, "GET", path, "")); got != ready || got.Status != "ready" {
		t.Fatalf("comparison changed the report: %+v", got)
	}
}

func TestProgramReportRevisionIsolation(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	const expected = `{"expected_revision":2}`
	path, original := createReport(t, f)
	f.expect(t, 200, "PUT", path, `{"expected_revision":1,"markdown":"Мой текст"}`)
	ready := readPolicyResponse[reportResponse](t, f.expect(t, 200, "POST", path+"/ready", expected))
	past := reportHistory(t, f, path)
	if len(past) != 1 {
		t.Fatalf("want one earlier revision, got %+v", past)
	}
	source := fmt.Sprintf("%s/revisions/%d", path, past[0].ID)
	for _, owner := range []int64{f.company, f.other} {
		// All three reports have a revision numbered 1, but not the same ID.
		other := plainAgentDraft(t, f, owner, "Чужая редакция")
		otherPath := fmt.Sprintf("%s/%d", reportsPath(owner), other.ID)
		f.expect(t, 200, "PUT", otherPath, `{"expected_revision":1,"markdown":"Новое"}`)
		foreign := reportHistory(t, f, otherPath)
		if len(foreign) != 1 || foreign[0].ID == past[0].ID {
			t.Fatalf("wrong history for %s: %+v", otherPath, foreign)
		}
		url := fmt.Sprintf("%s/revisions/%d", path, foreign[0].ID)
		f.expect(t, 404, "GET", url, "")
		f.expect(t, 404, "POST", url+"/restore", expected)
	}
	other := fmt.Sprintf("%s/%d/revisions", reportsPath(f.other), original.ID)
	f.expect(t, 404, "GET", other, "")
	f.expect(t, 404, "GET", fmt.Sprintf("%s/%d", other, past[0].ID), "")
	f.expect(t, 404, "POST", fmt.Sprintf("%s/%d/restore", other, past[0].ID), expected)
	for _, suffix := range []string{"0", "-1", "9223372036854775808"} {
		url := path + "/revisions/" + suffix
		f.expect(t, 400, "GET", url, "")
		f.expect(t, 400, "POST", url+"/restore", expected)
	}
	for _, body := range []string{
		`{}`, `{"expected_revision":0}`, `{"expected_revision":2,"expected_revision":2}`,
		`{"expected_revision":2,"markdown":"другой текст"}`, `{"expected_revision":2,"status":"ready"}`,
		`{"expected_revision":2,"company_id":1}`, `{"expected_revision":2,"report_id":1}`,
	} {
		f.expect(t, 400, "POST", source+"/restore", body)
	}
	f.expect(t, 409, "POST", source+"/restore", reviewFirst)
	assertPolicyResponse(t, f.request("GET", path+"/revisions", "", "", nil), 401)
	assertPolicyResponse(t, f.request("GET", source, "", "", nil), 401)
	assertPolicyResponse(t, f.request("POST", source+"/restore", "", expected, nil), 401)
	if got := readPolicyResponse[reportResponse](t, f.expect(t, 200, "GET", path, "")); got != ready ||
		!slices.Equal(past, reportHistory(t, f, path)) {
		t.Fatalf("a rejected request changed the report or its history: %+v", got)
	}
}

func TestProgramReportRevisionExpiredRestore(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	path, _ := createReport(t, f)
	const expected = `{"expected_revision":2}`
	f.expect(t, 200, "PUT", path, `{"expected_revision":1,"markdown":"Проверенный текст"}`)
	ready := readPolicyResponse[reportResponse](t, f.expect(t, 200, "POST", path+"/ready", expected))
	past := reportHistory(t, f, path)
	if len(past) != 1 {
		t.Fatalf("want one earlier revision, got %+v", past)
	}
	// Allow source reads but hold the archival write past the session deadline.
	blocker, err := f.pg.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if _, err := blocker.Exec("LOCK TABLE public.program_report_revisions IN SHARE MODE"); err != nil {
		t.Fatal(err)
	}
	restore := fmt.Sprintf("%s/revisions/%d/restore", path, past[0].ID)
	f.exec(t, "UPDATE public.user_sessions SET expires_at=clock_timestamp()+interval '1 second'")
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- f.request("POST", restore, f.token, expected, nil) }()
	waitForCompanyPolicyLock(t, f, "program_report_revisions", "RowExclusiveLock", false)
	f.exec(t, "SELECT pg_sleep(GREATEST(0, extract(epoch FROM expires_at-clock_timestamp()))) FROM public.user_sessions")
	if err := blocker.Commit(); err != nil {
		t.Fatal(err)
	}
	companyPolicyStatusFrom(t, result, 401)
	f.token = f.login(t, artexUsername)
	if got := readPolicyResponse[reportResponse](t, f.expect(t, 200, "GET", path, "")); got != ready ||
		!slices.Equal(past, reportHistory(t, f, path)) {
		t.Fatalf("an expired restore changed the report or its history: %+v", got)
	}
}

func TestProgramReportRevisionBrowser(t *testing.T) {
	if os.Getenv("ARTEX_TEST_REPORT_BROWSER") != "1" {
		t.Skip("set ARTEX_TEST_REPORT_BROWSER=1 with web/out, Playwright and Chromium available")
	}
	f := newPolicyHTTPFixture(t)
	plainAgentDraft(t, f, f.company, "# Отчёт\r\n\r\n[Первая](https://example.invalid/)  \r\n")
	f.runWorkspaceBrowser(t, "scripts/report-revisions-browser.mjs",
		"GET /api/companies/{companyID}/policy-versions", "GET /api/programs/{companyID}/documents",
		reportList, reportRead, reportSave, reportReady, reportHistoryList, reportHistoryRead, reportRestore,
		reportDownload, reportAttachmentList, reportAttachmentUpload, reportAttachmentDownload)
}
