package server

import (
	"os"
	"testing"
)

// Opt in after npm run build:static in web/. Use the real local session and
// report API with an isolated two-program database and no AI configuration.
func TestReportDraftBrowser(t *testing.T) {
	if os.Getenv("ARTEX_TEST_REPORT_BROWSER") != "1" {
		t.Skip("set ARTEX_TEST_REPORT_BROWSER=1 with web/out, Playwright and Chromium available")
	}
	newPolicyHTTPFixture(t).runWorkspaceBrowser(t, "scripts/report-draft-browser.mjs",
		"GET /api/companies/{companyID}/policy-versions", reportList, reportCreate, reportRead, reportSave)
}
