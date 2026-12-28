package server

import (
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
)

func checkReportDownload(t *testing.T, w *httptest.ResponseRecorder, filename, contentType, content string) {
	t.Helper()
	disposition, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
	if err != nil || disposition != "attachment" || params["filename"] != filename ||
		w.Header().Get("Content-Type") != contentType || w.Body.String() != content {
		t.Fatalf("expected a separate, byte-identical download of %q; got %v, %d bytes", filename, w.Header(), w.Body.Len())
	}
}

func TestProgramReportDownload(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	path, report := createReport(t, f)
	f.expect(t, 200, "POST", path+"/ready", reviewFirst)
	report.Status = "ready"
	w := f.expect(t, 200, "GET", path+"/download", "")
	checkReportDownload(t, w, fmt.Sprintf("report-%d.md", report.ID), "text/markdown; charset=utf-8", report.Markdown)
	if w.Header().Get("X-Report-Revision") != "1" {
		t.Fatal("missing saved revision on Markdown download")
	}
	if got := readPolicyResponse[reportResponse](t, f.expect(t, 200, "GET", path, "")); got != report {
		t.Fatal("downloading Markdown changed the saved report")
	}
	f.expect(t, 404, "GET", fmt.Sprintf("%s/%d/download", reportsPath(f.other), report.ID), "")
	assertPolicyResponse(t, f.request("GET", path+"/download", "", "", nil), 401)
	f.expect(t, 200, "PUT", path, `{"expected_revision":1,"markdown":"Новая редакция"}`)
	w = f.expect(t, 200, "GET", path+"/download", "")
	if w.Header().Get("X-Report-Revision") != "2" || w.Body.String() != "Новая редакция" {
		t.Fatal("downloaded text and revision must describe the same saved report")
	}
}

type attachmentResponse struct {
	ID        int64  `json:"id"`
	CompanyID int64  `json:"company_id"`
	ReportID  int64  `json:"report_id"`
	Filename  string `json:"filename"`
	Size      int    `json:"size"`
}

func uploadBody(t *testing.T, name, data string) (string, map[string]string) {
	t.Helper()
	var body strings.Builder
	m := multipart.NewWriter(&body)
	part, err := m.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte(data)); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	return body.String(), map[string]string{"Content-Type": m.FormDataContentType()}
}

func TestProgramReportAttachments(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	path, report := createReport(t, f)
	base := path + "/attachments"
	f.expect(t, 200, "POST", path+"/ready", reviewFirst)
	report.Status = "ready"
	files := []struct{ name, data string }{
		{"снимок 1.png", "\x89PNG\r\n\x1a\n\x00\xff"},
		{"notes.txt", "Строка 1\r\nСтрока 2\n "},
	}
	var want []attachmentResponse
	for _, file := range files {
		body, headers := uploadBody(t, file.name, file.data)
		w := f.request("POST", base, f.token, body, headers)
		assertPolicyResponse(t, w, 201)
		row := readPolicyResponse[attachmentResponse](t, w)
		if row.ID <= 0 || row.CompanyID != report.CompanyID || row.ReportID != report.ID ||
			row.Filename != file.name || row.Size != len(file.data) {
			t.Fatalf("wrong uploaded file metadata: %+v", row)
		}
		want = append(want, row)
	}
	f.token = f.login(t, artexUsername)
	if got := readPolicyResponse[reportResponse](t, f.expect(t, 200, "GET", path, "")); got != report {
		t.Fatal("attaching files changed the saved report")
	}
	got := readPolicyResponse[[]attachmentResponse](t, f.expect(t, 200, "GET", base, ""))
	if !slices.Equal(got, want) {
		t.Fatalf("reopened attachments = %+v; want %+v", got, want)
	}
	for i, row := range got {
		w := f.expect(t, 200, "GET", fmt.Sprintf("%s/%d", base, row.ID), "")
		checkReportDownload(t, w, files[i].name, "application/octet-stream", files[i].data)
	}
	// A browser may supply a generic Content-Type for a local icon.
	body, headers := uploadBody(t, "icon.ICO", "\x00\x00\x01\x00")
	assertPolicyResponse(t, f.request("POST", base, f.token, body, headers), 201)
}

func TestProgramReportAttachmentIsolation(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	path, report := createReport(t, f)
	base := path + "/attachments"
	body, headers := uploadBody(t, "recording.mp4", "\x00\x00\x00\x18ftypmp42\x00")
	w := f.request("POST", base, f.token, body, headers)
	assertPolicyResponse(t, w, 201)
	file := readPolicyResponse[attachmentResponse](t, w)
	suffix := fmt.Sprintf("/%d", file.ID)
	other, _ := createReport(t, f)
	b := plainAgentDraft(t, f, f.other, "Другой отчёт")
	foreign := fmt.Sprintf("%s/%d", reportsPath(f.other), b.ID)
	for _, owner := range []string{other, foreign} {
		f.expect(t, 404, "GET", owner+"/attachments"+suffix, "")
		if got := readPolicyResponse[[]attachmentResponse](t, f.expect(t, 200, "GET", owner+"/attachments", "")); got == nil || len(got) > 0 {
			t.Fatal("foreign attachment appeared in a different report")
		}
	}
	wrongProgram := fmt.Sprintf("%s/%d/attachments", reportsPath(f.other), report.ID)
	f.expect(t, 404, "GET", wrongProgram, "")
	f.expect(t, 404, "GET", wrongProgram+suffix, "")
	assertPolicyResponse(t, f.request("POST", wrongProgram, f.token, body, headers), 404)
	for _, invalid := range []string{"/0", "/-1", "/9223372036854775808", suffix + "?report_id=2"} {
		f.expect(t, 400, "GET", base+invalid, "")
	}
	assertPolicyResponse(t, f.request("POST", base, "", body, headers), 401)
	assertPolicyResponse(t, f.request("GET", base+suffix, "", "", nil), 401)
	assertPolicyResponse(t, f.request("GET", base, "", "", nil), 401)
	f.exec(t, "UPDATE public.user_sessions SET revoked_at=now()")
	f.expect(t, 401, "GET", base+suffix, "")
	assertPolicyResponse(t, f.request("POST", base, f.token, body, headers), 401)
	f.token = f.login(t, artexUsername)
	if got := readPolicyResponse[[]attachmentResponse](t, f.expect(t, 200, "GET", base, "")); !slices.Equal(got, []attachmentResponse{file}) {
		t.Fatal("rejected uploads modified the list")
	}
}

func TestProgramReportRejectedAttachment(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	path, _ := createReport(t, f)
	base := path + "/attachments"
	reject := func(body string, headers map[string]string, status int) {
		t.Helper()
		w := f.request("POST", base, f.token, body, headers)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("rejected upload: got %d, want %d no-store", w.Code, status)
		}
	}
	body, headers := uploadBody(t, "notes.txt", "hello")
	reject(body[:len(body)-10], headers, 400)
	reject(body, nil, 400)
	reject(body, map[string]string{"Content-Type": strings.Replace(headers["Content-Type"], "form-data", "mixed", 1)}, 400)
	reject(strings.Replace(body, `name="file"`, `name="other"`, 1), headers, 400)
	reject(strings.Replace(body, "hello", "", 1), headers, 400)
	// No record even if a valid first part is followed by a second file.
	end := strings.LastIndex(body, "--\r\n")
	reject(body[:end]+body[strings.Index(body, "\r\n"):], headers, 400)
	for _, name := range []string{"../notes.txt", `files\notes.txt`, "notes.exe", "invalid\x01.txt"} {
		invalid, h := uploadBody(t, name, "text")
		reject(invalid, h, 400)
	}
	reject(strings.Replace(body, "hello", strings.Repeat("x", 32<<20+1), 1), headers, 413)
	if got := readPolicyResponse[[]attachmentResponse](t, f.expect(t, 200, "GET", base, "")); got == nil || len(got) != 0 {
		t.Fatal("a rejected upload left a record")
	}
}

func TestProgramReportInterruptedUpload(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	path, _ := createReport(t, f)
	base := path + "/attachments"
	body, headers := uploadBody(t, "notes.txt", "text")
	// A closing multipart boundary is not proof the HTTP body completed.
	reader := io.MultiReader(strings.NewReader(body), iotest.ErrReader(io.ErrUnexpectedEOF))
	r := httptest.NewRequest(http.MethodPost, base, reader)
	r.Header.Set("Authorization", "Bearer "+f.token)
	r.Header.Set("Content-Type", headers["Content-Type"])
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	assertPolicyResponse(t, w, 400)
	if got := readPolicyResponse[[]attachmentResponse](t, f.expect(t, 200, "GET", base, "")); got == nil || len(got) > 0 {
		t.Fatal("incomplete HTTP body was persisted")
	}
}

func TestProgramReportFilesBrowser(t *testing.T) {
	if os.Getenv("ARTEX_TEST_REPORT_BROWSER") != "1" {
		t.Skip("set ARTEX_TEST_REPORT_BROWSER=1 with web/out, Playwright and Chromium available")
	}
	f := newPolicyHTTPFixture(t)
	plainAgentDraft(t, f, f.company, "# Отчёт\n\nТекст с пробелами.  \n")
	createReport(t, f)
	f.runWorkspaceBrowser(t, "scripts/report-files-browser.mjs",
		"GET /api/companies/{companyID}/policy-versions", "GET /api/programs/{companyID}/documents",
		reportList, reportRead, reportReady, reportSave,
		reportDownload, reportAttachmentList, reportAttachmentUpload, reportAttachmentDownload)
}
