package server

import (
	"fmt"
	"os"
	"testing"
)

// Run against static web assets and a disposable workspace. The agent output
// is supplied at the real Markdown delivery boundary, with no model or network.
func TestProgramReportProposalsBrowser(t *testing.T) {
	if os.Getenv("ARTEX_TEST_REPORT_BROWSER") != "1" {
		t.Skip("set ARTEX_TEST_REPORT_BROWSER=1 with web/out, Playwright and Chromium available")
	}
	f := newPolicyHTTPFixture(t)
	f.expect(t, 200, "PUT", templatesPath(f.company), `{"expected_revision":0,"selected":"custom","custom":"{{report}}"}`)
	for _, sample := range []struct{ original, proposal string }{
		{"# Отчёт А\n\nТекст для сохранения.\n", "# Отчёт А\n\nОтклонённая правка.\n"},
		{"# Отчёт Б\n\nТекст до правки.\n", "# Отчёт Б\n\nПредложенная правка.\n"},
		{"# Отчёт В\n\nТекст без различий.\n", "# Отчёт В\n\nТекст без различий.\n"},
	} {
		deliver := agentDocument(t, f, f.company)
		deliver(sample.original)
		draft := newestReport(t, f, f.company)
		path := fmt.Sprintf("%s/%d", reportsPath(f.company), draft.ID)
		f.expect(t, 200, "POST", path+"/ready", reviewFirst)
		deliver(sample.proposal)
	}

	f.runWorkspaceBrowser(t, "scripts/report-proposals-browser.mjs",
		"GET /api/companies/{companyID}/policy-versions", "GET /api/programs/{companyID}/documents",
		reportList, reportRead, reportSave, reportReady, reportProposalAccept, reportProposalReject, reportAttachmentList)
}
