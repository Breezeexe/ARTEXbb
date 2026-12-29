package server

import (
	"fmt"
	"net/http/httptest"
	"net/netip"
	"os"
	"reflect"
	"testing"
)

type reportResponse struct {
	ID              int64  `json:"id"`
	CompanyID       int64  `json:"company_id"`
	Revision        int64  `json:"revision"`
	Status          string `json:"status"`
	Markdown        string `json:"markdown"`
	PolicyVersionID int64  `json:"policy_version_id"`
}

func reportsPath(companyID int64) string {
	return fmt.Sprintf("/api/companies/%d/reports", companyID)
}

const reportBody = `{"markdown":"# Отчёт\r\n\nstatus: ready\n "}`

func createReport(t *testing.T, f *policyHTTPFixture) (string, reportResponse) {
	t.Helper()
	base := reportsPath(f.company)
	created := plainAgentDraft(t, f, f.company, "# Отчёт\r\n\nstatus: ready\n ")
	if created.ID <= 0 || created.CompanyID != f.company || created.Revision != 1 ||
		created.Status != "draft" || created.Markdown != "# Отчёт\r\n\nstatus: ready\n " {
		t.Fatal("new report must be a draft of the exact supplied text under the selected program")
	}
	return fmt.Sprintf("%s/%d", base, created.ID), created
}

func TestProgramReportReopenDraft(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	path, draft := createReport(t, f)
	if got := readPolicyResponse[reportResponse](t, f.expect(t, 200, "GET", path, "")); got != draft {
		t.Fatal("reopening a report changed it")
	}
	f.expect(t, 404, "GET", fmt.Sprintf("%s/%d", reportsPath(f.other), draft.ID), "")
	if rows := readPolicyResponse[[]reportResponse](t, f.expect(t, 200, "GET", reportsPath(f.other), "")); rows == nil || len(rows) != 0 {
		t.Fatal("reports from another program appeared in an empty list")
	}
}

const reviewFirst = `{"expected_revision":1}`

func TestProgramReportCatalogSharesProgramReports(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	const catalog = "/api/reports"
	type program struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	type response struct {
		Programs []program        `json:"programs"`
		Reports  []reportResponse `json:"reports"`
	}
	read := func() response {
		t.Helper()
		return readPolicyResponse[response](t, f.expect(t, 200, "GET", catalog, ""))
	}
	programs := []program{{f.company, "program A"}, {f.other, "program B"}}
	if got := read(); !reflect.DeepEqual(got.Programs, programs) || got.Reports == nil || len(got.Reports) != 0 {
		t.Fatalf("empty catalog = %+v, want both programs and [] reports", got)
	}

	// Both reports use the same Markdown heading and belong to different programs.
	pathA, a := createReport(t, f)
	baseB := reportsPath(f.other)
	b := plainAgentDraft(t, f, f.other, a.Markdown)
	pathB := fmt.Sprintf("%s/%d", baseB, b.ID)
	b.Status = "ready"
	f.expect(t, 200, "POST", pathB+"/ready", reviewFirst)

	check := func() {
		t.Helper()
		got := read()
		if !reflect.DeepEqual(got.Programs, programs) || len(got.Reports) != 2 {
			t.Fatalf("catalog must show both programs and exactly two reports: %+v", got)
		}
		want := map[int64]reportResponse{a.ID: a, b.ID: b}
		for _, row := range got.Reports {
			detail, exists := want[row.ID]
			delete(want, row.ID)
			summary := detail
			summary.Markdown = ""
			if !exists || row != summary {
				t.Fatalf("unexpected catalog summary: %+v", row)
			}
			owner := reportsPath(row.CompanyID)
			rows := readPolicyResponse[[]reportResponse](t, f.expect(t, 200, "GET", owner, ""))
			if len(rows) != 1 || rows[0] != row {
				t.Fatalf("catalog and program list differ: %+v vs %+v", row, rows)
			}
			path := fmt.Sprintf("%s/%d", owner, row.ID)
			if reopened := readPolicyResponse[reportResponse](t, f.expect(t, 200, "GET", path, "")); reopened != detail {
				t.Fatalf("catalog reopened %+v, want %+v", reopened, detail)
			}
		}
	}
	check()

	b.Markdown, b.Revision, b.Status = "# Отчёт\n\nНовая редакция B", 2, "draft"
	f.expect(t, 200, "PUT", pathB, `{"expected_revision":1,"markdown":"# Отчёт\n\nНовая редакция B"}`)
	check()
	a.Status = "ready"
	f.expect(t, 200, "POST", pathA+"/ready", reviewFirst)
	check()

	f.expect(t, 400, "GET", catalog+"?company_id=1", "")
	f.expect(t, 405, "POST", catalog, reportBody)
	check()
}

func TestProgramReportCatalogRequiresLiveOperator(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	const catalog = "/api/reports"
	assertPolicyResponse(t, f.request("GET", catalog, "", "", nil), 401)
	f.expect(t, 200, "GET", catalog, "")
	// A cached positive authentication result is not sufficient for listing reports.
	f.exec(t, "UPDATE public.user_sessions SET revoked_at=now()")
	f.expect(t, 401, "GET", catalog, "")
}

func TestProgramReportCatalogSessionExpiresWhileWaiting(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	createReport(t, f)
	blocker, err := f.pg.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if _, err := blocker.Exec("LOCK TABLE public.program_reports IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	f.exec(t, "UPDATE public.user_sessions SET expires_at=clock_timestamp()+interval '1 second'")
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- f.request("GET", "/api/reports", f.token, "", nil) }()
	waitForCompanyPolicyLock(t, f, "program_reports", "AccessShareLock", false)
	f.exec(t, "SELECT pg_sleep(GREATEST(0, extract(epoch FROM expires_at-clock_timestamp()))) FROM public.user_sessions")
	if err := blocker.Commit(); err != nil {
		t.Fatal(err)
	}
	companyPolicyStatusFrom(t, result, 401)
}

func TestProgramReportReadiness(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	path, want := createReport(t, f)
	check := func(method, suffix, body string) {
		t.Helper()
		if got := readPolicyResponse[reportResponse](t, f.expect(t, 200, method, path+suffix, body)); got != want {
			t.Fatalf("%s %s: got %+v; want %+v", method, suffix, got, want)
		}
	}
	want.Status = "ready"
	check("POST", "/ready", reviewFirst)
	check("GET", "", "")
	check("PUT", "", `{"expected_revision":1,"markdown":"# Отчёт\r\n\nstatus: ready\n "}`)
	check("GET", "", "")

	// Even a single trailing space is part of the reviewed text.
	want.Status, want.Revision, want.Markdown = "draft", 2, "# Отчёт\r\n\nstatus: ready\n"
	check("PUT", "", `{"expected_revision":1,"markdown":"# Отчёт\r\n\nstatus: ready\n"}`)
	f.expect(t, 409, "POST", path+"/ready", reviewFirst)
	f.expect(t, 409, "PUT", path, `{"expected_revision":1,"markdown":"stale edit"}`)
	check("GET", "", "")
	rows := readPolicyResponse[[]reportResponse](t, f.expect(t, 200, "GET", reportsPath(f.company), ""))
	summary := want
	summary.Markdown = ""
	if len(rows) != 1 || rows[0] != summary {
		t.Fatalf("want exactly one draft in the same program; got %+v", rows)
	}
	want.Status = "ready"
	check("POST", "/ready", `{"expected_revision":2}`)
	check("GET", "", "")
}

func TestProgramReportOnlyExplicitDecision(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	base := reportsPath(f.company)
	for _, body := range []string{
		`{}`, `{"markdown":null}`, `{"markdown":"\ud800"}`,
		`{"markdown":"auto","status":"ready"}`, `{"markdown":"auto","company_id":1}`,
	} {
		f.expect(t, 405, "POST", base, body)
	}
	path, draft := createReport(t, f)
	for _, body := range []string{
		`{"expected_revision":1,"markdown":"edit","status":"ready"}`,
		`{"expected_revision":1,"markdown":"edit","company_id":2}`,
		`{"expected_revision":1,"markdown":"edit","policy_version_id":1}`,
		`{"expected_revision":1,"markdown":null}`, `{"markdown":"edit"}`,
	} {
		f.expect(t, 400, "PUT", path, body)
	}
	for _, body := range []string{
		`{}`, `{"expected_revision":0}`, `{"expected_revision":2,"expected_revision":1}`,
		`{"expected_revision":1,"markdown":"replacement"}`, `{"expected_revision":1,"source":"agent"}`,
		`{"expected_revision":1,"policy_version_id":1}`,
	} {
		f.expect(t, 400, "POST", path+"/ready", body)
	}
	other := fmt.Sprintf("%s/%d", reportsPath(f.other), draft.ID)
	f.expect(t, 404, "POST", other+"/ready", reviewFirst)
	f.expect(t, 404, "PUT", other, `{"expected_revision":1,"markdown":"other"}`)
	if got := readPolicyResponse[reportResponse](t, f.expect(t, 200, "GET", path, "")); got != draft {
		t.Fatal("invalid input or a different program changed the draft")
	}
}

func TestProgramReportRequiresLiveOperator(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	path, draft := createReport(t, f)
	s := &Server{m: f.s.m}
	WithLocalWorkspace(netip.MustParseAddr("172.29.0.1"))(s)
	h := s.Handler()
	token := openWorkspace(t, h)
	for _, tc := range []struct{ method, path, body string }{
		{"GET", reportsPath(f.company), ""},
		{"GET", templatesPath(f.company), ""},
		{"GET", path, ""},
		{"PUT", path, `{"expected_revision":1,"markdown":"changed"}`},
		{"POST", path + "/ready", reviewFirst},
	} {
		w := workspaceHTTP(t, h, workspaceRequest(tc.method, tc.path, "", tc.body), 401)
		assertPolicyResponse(t, w, 401)
	}
	// Revoke between the middleware check and the operator transaction.
	r := workspaceRequest("POST", path+"/ready", token, "")
	r.Body = bodyWithAction(reviewFirst, func() {
		f.exec(t, "UPDATE public.user_sessions SET revoked_at=now()")
	})
	workspaceHTTP(t, h, r, 401)
	token = openWorkspace(t, h)
	reopen := workspaceHTTP(t, h, workspaceRequest("GET", path, token, ""), 200)
	if readPolicyResponse[reportResponse](t, reopen) != draft {
		t.Fatal("a missing or revoked session changed the draft")
	}
	w := workspaceHTTP(t, h, workspaceRequest("POST", path+"/ready", token, reviewFirst), 200)
	draft.Status = "ready"
	if readPolicyResponse[reportResponse](t, w) != draft {
		t.Fatal("a fresh workspace session should be able to confirm the same text")
	}
}

func TestProgramReportSessionExpiresWhileWaiting(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	path, draft := createReport(t, f)
	blocker, err := f.pg.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if _, err := blocker.Exec("LOCK TABLE public.program_reports IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	f.exec(t, "UPDATE public.user_sessions SET expires_at=clock_timestamp()+interval '1 second'")
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- f.request("POST", path+"/ready", f.token, reviewFirst, nil) }()
	waitForCompanyPolicyLock(t, f, "program_reports", "RowShareLock", false)
	f.exec(t, "SELECT pg_sleep(GREATEST(0, extract(epoch FROM expires_at-clock_timestamp()))) FROM public.user_sessions")
	if err := blocker.Commit(); err != nil {
		t.Fatal(err)
	}
	companyPolicyStatusFrom(t, result, 401)
	f.token = f.login(t, artexUsername)
	if got := readPolicyResponse[reportResponse](t, f.expect(t, 200, "GET", path, "")); got != draft {
		t.Fatal("an expired decision made the report ready")
	}
}

func TestProgramReportConcurrentSaveAndDecision(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	path, draft := createReport(t, f)
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- f.request("POST", path+"/ready", f.token, reviewFirst, nil) }()
	f.expect(t, 200, "PUT", path, `{"expected_revision":1,"markdown":"New text"}`)
	// Either the decision was first (on the old text only) or it was stale.
	w := <-result
	switch w.Code {
	case 200:
		confirmed := readPolicyResponse[reportResponse](t, w)
		if confirmed.Markdown != draft.Markdown || confirmed.Status != "ready" || confirmed.Revision != 1 {
			t.Fatal("decision was applied to unreviewed text")
		}
	case 409:
	default:
		t.Fatalf("concurrent decision: HTTP %d", w.Code)
	}
	draft.Markdown, draft.Revision = "New text", 2
	if got := readPolicyResponse[reportResponse](t, f.expect(t, 200, "GET", path, "")); got != draft {
		t.Fatal("new text must remain Draft in either order")
	}
}

func TestProgramReportCatalogBrowser(t *testing.T) {
	if os.Getenv("ARTEX_TEST_REPORT_BROWSER") != "1" {
		t.Skip("set ARTEX_TEST_REPORT_BROWSER=1 with web/out, Playwright and Chromium available")
	}
	f := newPolicyHTTPFixture(t)
	// The catalog only reads existing reports. Give the editor two different
	// bodies under the same heading, independently of the draft source.
	f.exec(t, "INSERT INTO public.program_reports (company_id, markdown) VALUES ($1, $2), ($3, $4)",
		f.company, "# Заголовок\n\nТекст A", f.other, "# Заголовок\n\nТекст B")
	f.runWorkspaceBrowser(t, "scripts/report-catalog-browser.mjs",
		"GET /api/companies/{companyID}/policy-versions", "GET /api/programs/{companyID}/documents",
		reportCatalogList, reportList, reportRead, reportSave, reportReady)
}

// Use the same opt-in static build and disposable workspace as the draft editor.
func TestProgramReportReadinessBrowser(t *testing.T) {
	if os.Getenv("ARTEX_TEST_REPORT_BROWSER") != "1" {
		t.Skip("set ARTEX_TEST_REPORT_BROWSER=1 with web/out, Playwright and Chromium available")
	}
	f := newPolicyHTTPFixture(t)
	first := saveReportRules(t, f, f.company, "Исходные правила")
	approveReportRules(t, f, f.company, first)
	plainAgentDraft(t, f, f.company, "# Наблюдения\n\nТекст для проверки.\n")

	// B's most recent approval was revoked. Neither the program overview nor
	// a new report should fall back to B's older, still-approved revision.
	approveReportRules(t, f, f.other, saveReportRules(t, f, f.other, "Прежние правила Б"))
	latest := saveReportRules(t, f, f.other, "Отозванные правила Б")
	approveReportRules(t, f, f.other, latest)
	f.expect(t, 200, "POST", policyPath(f.other, policySuffix(latest)+"/revoke"), policyRevokeBody)
	plainAgentDraft(t, f, f.other, "# Отчёт Б\n")
	f.runWorkspaceBrowser(t, "scripts/report-readiness-browser.mjs",
		"/api/companies/{companyID}/policy-versions", "/api/companies/{companyID}/policy-versions/",
		"GET /api/programs/{companyID}/documents", reportAttachmentList,
		reportList, reportRead, reportSave, reportReady)
}
