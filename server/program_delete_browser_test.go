package server

import (
	"os"
	"testing"
)

func TestProgramDeleteBrowser(t *testing.T) {
	if os.Getenv("ARTEX_TEST_DELETE_BROWSER") != "1" {
		t.Skip("set ARTEX_TEST_DELETE_BROWSER=1 with web/out, Playwright and Chromium available")
	}
	f := newPolicyHTTPFixture(t)
	a := programMaterials(t, f, f.company, "A")
	b := programMaterials(t, f, f.other, "B")
	f.expect(t, 201, "POST", policyPath(f.other, ""), policyDraftBody)
	kept := snapshotMaterials(t, f, append(b, policyPath(f.other, "")))
	failFirstProgramDelete(t, f)
	f.runWorkspaceBrowser(t, "scripts/program-delete-browser.mjs",
		"DELETE /api/companies/{id}", "GET /api/assets/counts", "GET "+policyCollectionPath,
		"GET "+documentsRoute, "GET "+documentRoute, reportList, reportRead, reportAttachmentList)
	checkMaterials(t, f, kept)
	for _, url := range a {
		f.expect(t, 404, "GET", url, "")
	}
}
