package server

import (
	"fmt"
	"os"
	"testing"
)

// Exercise the static application and the real session + policy handlers.
// No other application endpoints or external services are needed.
func TestRuleReviewBrowser(t *testing.T) {
	if os.Getenv("ARTEX_TEST_REVIEW_BROWSER") != "1" {
		t.Skip("requires web/out and local Playwright + Chromium")
	}
	f := newPolicyHTTPFixture(t)
	const source = "Scope: Catalogue\r\nExcluded: Catalogue\r\nProhibited: publication\r\nCondition: English\r\nMaybe later?"
	f.expect(t, 201, "POST", policyPath(f.company, ""), fmt.Sprintf(`{"source_type":"manual","source_document":%q,"normalized_policy":{}}`, source))
	f.runWorkspaceBrowser(t, "scripts/rule-review-browser.mjs",
		"/api/companies/{companyID}/policy-versions", "/api/companies/{companyID}/policy-versions/")
}
