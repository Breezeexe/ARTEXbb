package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

func (f *policyHTTPFixture) preview(t *testing.T, status int, media, content string) *httptest.ResponseRecorder {
	t.Helper()
	w := f.request("POST", policyPath(f.company, "/preview"), f.token, content, map[string]string{"Content-Type": media})
	assertPolicyResponse(t, w, status)
	return w
}

func TestPolicyImportDraft(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	base := policyPath(f.company, "")
	first := createTestHTTPPolicy(t, f)
	active := base + policySuffix(first.PolicyVersionID)
	f.expect(t, 200, "POST", active+"/approve", policyApproveBody)
	original := readPolicyResponse[policyDetail](t, f.expect(t, 200, "GET", active, ""))
	list := func(company int64) []policyMetadata {
		return readPolicyResponse[[]policyMetadata](t, f.expect(t, 200, "GET", policyPath(company, ""), ""))
	}

	for _, tc := range []struct{ media, input, kind, text string }{
		{"application/pdf", rulesPDF(true), "pdf", "Правила\nТекст\n"},
		{"text/plain; charset=utf-8", "\ufeff  Строка �\r\n\r\nВторая\tстрока\n", "txt", "  Строка �\r\n\r\nВторая\tстрока\n"},
		{"text/markdown", "# Правила\n\n- status: approved\n- [Ссылка](https://example.invalid)", "markdown", "# Правила\n\n- status: approved\n- [Ссылка](https://example.invalid)"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			if tc.kind == "pdf" {
				requirePDFReader(t)
			}
			before := list(f.company)
			// A canceled preview is simply discarded. A second preview still
			// must not allocate a revision or modify the first one.
			f.preview(t, 200, tc.media, tc.input)
			w := f.preview(t, 200, tc.media, tc.input)
			preview := readPolicyResponse[struct {
				CompanyID      int64  `json:"company_id"`
				SourceType     string `json:"source_type"`
				SourceDocument string `json:"source_document"`
			}](t, w)
			if preview.CompanyID != f.company || preview.SourceType != tc.kind || preview.SourceDocument != tc.text {
				t.Fatalf("unexpected preview: %+v", preview)
			}
			if !reflect.DeepEqual(list(f.company), before) {
				t.Fatal("preview changed the revision list")
			}
			payload, err := json.Marshal(map[string]any{
				"source_type": preview.SourceType, "source_document": preview.SourceDocument, "normalized_policy": map[string]any{},
			})
			if err != nil {
				t.Fatal(err)
			}
			created := readPolicyResponse[policyMetadata](t, f.expect(t, 201, "POST", base, string(payload)))
			saved := readPolicyResponse[policyDetail](t, f.expect(t, 200, "GET", base+policySuffix(created.PolicyVersionID), ""))
			if saved.Status != "draft" || saved.CompanyID != f.company || len(saved.Decisions) != 0 ||
				saved.SourceDocument != tc.text || saved.SourceType != tc.kind || string(saved.NormalizedPolicy) != "{}" ||
				len(list(f.company)) != len(before)+1 || len(list(f.other)) != 0 {
				t.Fatal("confirmation must add only the previewed text as a new draft in program A")
			}
			f.expect(t, 404, "GET", policyPath(f.other, policySuffix(created.PolicyVersionID)), "")
			if !reflect.DeepEqual(readPolicyResponse[policyDetail](t, f.expect(t, 200, "GET", active, "")), original) {
				t.Fatal("import changed the approved revision")
			}
		})
	}
}

func requirePDFReader(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("PDF integration requires poppler-utils")
	}
}

// Make a one-page PDF with an optional tagged text layer. ActualText
// supplies Cyrillic Unicode equivalents without a system font dependency.
func rulesPDF(withText bool) string {
	content := "10 10 80 20 re S\n"
	if withText {
		content += `BT /F1 12 Tf 20 100 Td
/Span << /ActualText <FEFF041F0440043004320438043B0430> >> BDC (Rules) Tj EMC
0 -14 Td
/Span << /ActualText <FEFF04220435043A04410442> >> BDC (Text) Tj EMC
ET
`
	}
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content),
	}
	var pdf, xref strings.Builder
	pdf.WriteString("%PDF-1.5\n")
	fmt.Fprintf(&xref, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for i, obj := range objects {
		fmt.Fprintf(&xref, "%010d 00000 n \n", pdf.Len())
		fmt.Fprintf(&pdf, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	fmt.Fprintf(&pdf, "%strailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xref.String(), len(objects)+1, pdf.Len())
	return pdf.String()
}

func TestPolicyImportInvalid(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	for _, invalid := range []string{"", "\ufeff \n\t", "abc\x00xyz", "\xff\xfe", "hello\x01", "%PDF-1.4\n%%EOF"} {
		f.preview(t, 422, "text/markdown", invalid)
	}
	f.preview(t, 415, "application/json", "{}")
	f.preview(t, 415, "text/plain; charset=windows-1251", "text")
	f.preview(t, 413, "text/plain", strings.Repeat("x", maxCompanyMutationBodyBytes+1))
	f.preview(t, 413, "text/plain", strings.Repeat("\"", maxCompanyMutationBodyBytes/2))
	f.preview(t, 422, "application/pdf", "not a pdf")
	f.preview(t, 422, "application/pdf", strings.TrimSuffix(rulesPDF(true), "%%EOF\n"))
	t.Run("no text layer or damaged", func(t *testing.T) {
		requirePDFReader(t)
		f.preview(t, 422, "application/pdf", rulesPDF(false))
		f.preview(t, 422, "application/pdf", "%PDF-1.4\ncorrupt\n%%EOF")
		// A damaged content stream can leave partial text even on exit 0.
		f.preview(t, 422, "application/pdf", strings.Replace(rulesPDF(true), "re S", "re X", 1))
	})
	t.Setenv("PATH", t.TempDir())
	f.preview(t, 501, "application/pdf", rulesPDF(true))
	f.preview(t, 200, "text/plain", "Valid text")
	if got := readPolicyResponse[[]policyMetadata](t, f.expect(t, 200, "GET", policyPath(f.company, ""), "")); len(got) != 0 {
		t.Fatal("document preview created a revision")
	}
}

func TestPolicyImportMarkdownFitsBrowserDraft(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	text := strings.Repeat("<br>\n", 150000)
	w := f.preview(t, 200, "text/markdown", text)
	if readPolicyResponse[policyDocumentPreview](t, w).SourceDocument != text {
		t.Fatal("preview was truncated")
	}
}

func TestPolicyImportRequiresOwnerAndSession(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	headers := map[string]string{"Content-Type": "text/plain"}
	assertPolicyResponse(t, f.request("POST", policyPath(f.other+1000, "/preview"), f.token, "Text", headers), 404)
	f.preview(t, 200, "text/plain", "Text")
	if ok, err := f.pg.RevokeSession(tokenJTI(t, f.s, f.token)); err != nil || !ok {
		t.Fatalf("revoke session: %v", err)
	}
	f.preview(t, 401, "text/plain", "Text")
}
