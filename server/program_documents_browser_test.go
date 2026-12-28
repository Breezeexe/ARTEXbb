package server

import (
	"os"
	"testing"
)

// Opt in with the exported frontend, Playwright and a local Chromium binary.
// No model is configured or reachable through this fixture.
func TestProgramDocumentsBrowser(t *testing.T) {
	if os.Getenv("ARTEX_TEST_DOCUMENTS_BROWSER") != "1" {
		t.Skip("set ARTEX_TEST_DOCUMENTS_BROWSER=1 after npm run build:static")
	}
	newPolicyHTTPFixture(t).runWorkspaceBrowser(t, "scripts/program-documents-browser.mjs",
		"GET "+policyCollectionPath, "GET "+documentsRoute, "POST "+documentsRoute,
		"GET "+documentRoute, "PUT "+documentRoute, downloadDocument, getDocumentRevision, restoreDocumentRevision)
}
