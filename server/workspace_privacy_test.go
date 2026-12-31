package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
)

func TestWorkspacePrivateApprovalRefusesGrant(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	f.s.m.interceptor = intercept.New(f.pg)
	input := []byte(`{"command":"fixture show","note":"Authorization: Bearer BB31_SYNTHETIC_419"}`)
	id, err := f.pg.CreateInterceptPending(0, 0, "", "fixture", "Bash", input, "review")
	if err != nil {
		t.Fatal(err)
	}
	before, err := f.pg.ListInterceptRules()
	if err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf("/api/intercept/pending/%d", id)
	for _, path := range []string{"/always-allow", "/decide"} {
		w := f.request("POST", base+path, f.token, `{"decision":"allowed"}`, nil)
		if w.Code != 409 || strings.Contains(w.Body.String(), "BB31_SYNTHETIC_419") {
			t.Errorf("%s: expected refusal of a redacted request, got %d", path, w.Code)
		}
	}
	if after, err := f.pg.ListInterceptRules(); err != nil || len(before) != len(after) {
		t.Fatal("redacted request changed permanent rules")
	}
	if w := f.request("POST", base+"/decide", f.token, `{"decision":"denied"}`, nil); w.Code != 200 {
		t.Fatalf("denial must remain available, got %d", w.Code)
	}
}

func TestWorkspaceApprovalPrivacy(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	const marker = "BB31_SYNTHETIC_419"
	const reason = "outside approved rules"
	input := []byte(`{"note":"Authorization: Bearer BB31_SYNTHETIC_419"}`)
	id, err := f.pg.CreateDecidedIntercept(0, 0, "123", "fixture", "local", input, "denied", reason,
		&db.InterceptAudit{InitialAction: "deny", InitialReason: reason, CapturedAt: time.Now().UTC(),
			Context: []db.InterceptContextEntry{{Text: "Cookie: sid=" + marker}}})
	if err != nil {
		t.Fatal(err)
	}
	pending, err := f.pg.CreateInterceptPending(0, 0, "123", "fixture", "local", input, reason)
	if err != nil {
		t.Fatal(err)
	}
	f.token = f.login(t, artexUsername)
	detail := fmt.Sprintf("/api/intercept/history/%d", id)
	for _, path := range []string{
		"/api/intercept/history", "/api/intercept/history?page=1",
		"/api/intercept/task/123", "/api/intercept/task/123?status=denied",
		"/api/intercept/pending", fmt.Sprintf("/api/intercept/pending/%d", pending), detail,
	} {
		w := f.request("GET", path, f.token, "", nil)
		if w.Code != 200 || !strings.Contains(w.Body.String(), reason) || strings.Contains(w.Body.String(), marker) {
			t.Errorf("%s: status=%d, expected a sanitized reason and no marker", path, w.Code)
		}
		if path == detail {
			var row db.InterceptDetail
			if json.Unmarshal(w.Body.Bytes(), &row) != nil || row.ID != id || row.Status != "denied" ||
				row.Audit == nil || row.Audit.InitialAction != "deny" || row.Audit.CapturedAt.IsZero() {
				t.Error("sanitization lost decision metadata")
			}
		}
	}
}

func TestWorkspaceRefusesPrivateTextWithoutChangingDocuments(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	sink, stderr := captureLogSink(t)
	docs := documentsPath(f.company)
	doc := readPolicyResponse[documentResponse](t, f.expect(t, 201, "POST", docs, firstDocument))
	docPath := fmt.Sprintf("%s/%d", docs, doc.ID)
	path, report := createReport(t, f)
	const marker = "BB31_SYNTHETIC_419"
	for _, tc := range []struct{ method, path, body string }{
		{"POST", docs, `{"title":"Cookie: sid=BB31_SYNTHETIC_419","markdown":"public"}`},
		{"PUT", docPath, `{"title":"Title","markdown":"Authorization: Bearer BB31_SYNTHETIC_419","expected_revision":1}`},
		{"PUT", path, `{"markdown":"[link](https://example.invalid/?access_token=BB31_SYNTHETIC_419)","expected_revision":1}`},
	} {
		w := f.expect(t, 400, tc.method, tc.path, tc.body)
		if strings.Contains(w.Body.String(), marker) {
			t.Fatal("sensitive content returned in diagnostics")
		}
	}
	body, headers := uploadBody(t, "sample.log", "Cookie: session=BB31_SYNTHETIC_419")
	w := f.request("POST", path+"/attachments", f.token, body, headers)
	assertPolicyResponse(t, w, 400)
	if strings.Contains(w.Body.String(), marker) || len(readPolicyResponse[[]attachmentResponse](t, f.expect(t, 200, "GET", path+"/attachments", ""))) != 0 {
		t.Fatal("sensitive file was shown or persisted")
	}
	f.token = f.login(t, artexUsername)
	for url, want := range map[string]string{docPath: doc.Markdown, path: report.Markdown} {
		w := f.expect(t, 200, "GET", url+"/download", "")
		if w.Body.String() != want || strings.Contains(w.Header().Get("Content-Disposition"), marker) {
			t.Fatal("refusal changed the saved document")
		}
	}
	if got := readPolicyResponse[[]documentResponse](t, f.expect(t, 200, "GET", docs, "")); len(got) != 1 || got[0].Revision != 1 {
		t.Fatal("private text reached catalog")
	}
	lines, _ := sink.recent(0, 0)
	var denials int
	for _, line := range lines {
		if !strings.Contains(line.Text, "reason=sensitive_content") {
			continue
		}
		if _, err := time.Parse(time.RFC3339, line.TS); err != nil || !strings.Contains(line.Text, fmt.Sprintf("program=%d", f.company)) || !strings.Contains(line.Text, "action=") {
			t.Fatal("audit entry lost its time, program or action")
		}
		denials++
	}
	if denials != 4 || strings.Contains(sinkText(sink)+stderr.String(), marker) {
		t.Fatal("denials missing from audit or sensitive text reached logs")
	}
}

func TestWorkspaceProtectsHistoricalReportsAndExports(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	const marker = "BB31_SYNTHETIC_419"
	const input = "Keep this\nAuthorization: Custom " + marker + "\nEnd of text"
	deliver := agentDocument(t, f, f.company)
	deliver(input)
	row := newestReport(t, f, f.company)
	path := fmt.Sprintf("%s/%d", reportsPath(f.company), row.ID)
	if strings.Contains(row.Markdown, marker) || !strings.Contains(row.Markdown, "Keep this") {
		t.Fatal("unsafe or empty generated draft")
	}
	var source string
	if err := f.pg.QueryRow("SELECT report FROM public.findings WHERE id=(SELECT source_finding_id FROM public.program_reports WHERE id=$1)", row.ID).Scan(&source); err != nil || strings.Contains(source, marker) || !strings.Contains(source, "End of text") {
		t.Fatal("unsafe source report retained")
	}
	f.exec(t, "UPDATE public.program_reports SET markdown=$1 WHERE id=$2", input, row.ID)
	deliver(input + "\nProposed change")
	for _, suffix := range []string{"", "/download"} {
		result := f.expect(t, 200, "GET", path+suffix, "").Body.String()
		if strings.Contains(result, marker) || !strings.Contains(result, "End of text") {
			t.Fatal("reopened historical data exposed authorization")
		}
	}
	w := f.expect(t, 404, "GET", fmt.Sprintf("%s/%d/download", reportsPath(f.other), row.ID), "")
	if strings.Contains(w.Body.String(), "Keep this") || w.Header().Get("Content-Disposition") != "" {
		t.Fatal("foreign report was disclosed")
	}
}

func TestWorkspaceHidesHistoricalAuthorizationInLogsAndProfiles(t *testing.T) {
	s, _, request := trafficEvidenceServer(t)
	pg := s.m.PG()
	const marker = "BB31_SYNTHETIC_419"
	const key = "W9Z4"
	const endpoint = "https://example.invalid/v1?access_token=" + marker
	s.llmCfg.BaseURL = endpoint
	profileID, err := pg.SaveProfile(&db.LLMProfile{Name: "BB31-profile", Format: "openai", Model: "demo", APIKey: key, BaseURL: "https://u:" + marker + "@example.invalid/v1", ExtraBody: `{"client_secret":"BB31_SYNTHETIC_419"}`})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pg.Exec("DELETE FROM llm_profiles WHERE id=$1", profileID) })
	if err := pg.InsertLLMRecord(&db.LLMRecord{SessionID: "BB31-log", Status: "error", Model: "demo", Error: marker,
		RequestBody: `{"messages":[{"text":"Authorization: Bearer BB31_SYNTHETIC_419"}]}`,
		RawResponse: marker, RawRequest: `{"password":"BB31_SYNTHETIC_419"}`}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pg.Exec("DELETE FROM llm_records WHERE session_id='BB31-log'") })
	var id int64
	var stored string
	if err := pg.QueryRow(`SELECT id, row_to_json(r)::text FROM llm_records r WHERE session_id='BB31-log' ORDER BY id DESC LIMIT 1`).Scan(&id, &stored); err != nil || strings.Contains(stored, marker) {
		t.Fatal("unsafe model record stored")
	}
	// Pre-fix record read after reopening.
	if _, err := pg.Exec("UPDATE llm_records SET raw_response=$1, error=$1 WHERE id=$2", marker, id); err != nil {
		t.Fatal(err)
	}
	oldLog, err := pg.InsertLog("info", "llm-test", "connection attempt provider=demo model=m base_url=https://test.invalid attempt=1 attempts=1 status=401 response_body="+marker)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pg.Exec("DELETE FROM server_logs WHERE id=$1", oldLog) })
	for path, keep := range map[string]string{
		"/api/llm/records?session=BB31-log":    "BB31-log",
		fmt.Sprintf("/api/llm/records/%d", id): "BB31-log",
		"/api/logs/history?limit=500":          "llm-test",
		"/api/llm/profiles":                    `"profiles":[]`,
		"/api/llm":                             "codex-chatgpt",
	} {
		w := request("GET", path, "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), keep) || strings.Contains(w.Body.String(), marker) || strings.Contains(w.Body.String(), key) {
			t.Errorf("unsafe or empty diagnostic: %s", path)
		}
	}
}

func TestWorkspaceHidesHistoricalCredentialActivity(t *testing.T) {
	s, _, request := trafficEvidenceServer(t)
	task, err := s.m.CreateTaskWithOptions("local activity", "privacy check", db.TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.m.DeleteTask(task.ID, DeleteTaskOptions{})
	const marker = "BB31_SYNTHETIC_419"
	a := db.Activity{Worker: "fixture", Kind: "tool_result", Tool: "list_task_credentials", Summary: marker, Detail: marker}
	id, err := task.Store.AppendActivity(a)
	if err != nil {
		t.Fatal(err)
	}
	dto := activityDTO(a)
	if dto.Tool != a.Tool || dto.Worker != a.Worker || strings.Contains(dto.Summary+dto.Detail, marker) {
		t.Error("credential activity visible in summary")
	}
	w := request("GET", fmt.Sprintf("/api/exploration/activity/%d?task=%s", id, task.ID), "")
	if w.Code != 200 || strings.Contains(w.Body.String(), marker) {
		t.Errorf("credential activity detail exposed or missing: status=%d", w.Code)
	}

	// Both archive layouts must project the same historical data as the API.
	taskID := mustTaskID(t, task.ID)
	pg := s.m.PG()
	if err := pg.InsertLLMRecord(&db.LLMRecord{TaskID: task.ID, SessionID: "bb31-archive", Status: "error", Model: "demo"}); err != nil {
		t.Fatal(err)
	}
	defer pg.Exec("DELETE FROM llm_records WHERE task_id=$1", task.ID)
	if _, err := pg.Exec("UPDATE llm_records SET raw_request=$1,error=$1 WHERE task_id=$2", marker, task.ID); err != nil {
		t.Fatal(err)
	}
	var stream bytes.Buffer
	streamed, err := pg.SnapshotTaskArchiveWithLLMRecords(taskID, &stream)
	if err != nil {
		t.Fatal(err)
	}
	embedded, err := pg.SnapshotTaskArchive(taskID)
	if err != nil {
		t.Fatal(err)
	}
	for name, payload := range map[string]string{"activity": string(streamed.Tables["activity"]), "embedded": string(embedded.Tables["llm_records"]), "stream": stream.String()} {
		if strings.Contains(payload, marker) || !strings.Contains(payload, `"id":`) {
			t.Errorf("unsafe or empty archive section %s", name)
		}
	}
}

func TestPrivateAttachmentNonUTF8(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	path, report := createReport(t, f)
	var data bytes.Buffer
	data.WriteString("\xff\xfe")
	for _, c := range []byte("Authorization: Bearer BB31_SYNTHETIC_419") {
		data.WriteByte(c)
		data.WriteByte(0)
	}
	body, headers := uploadBody(t, "note.log", data.String())
	assertPolicyResponse(t, f.request("POST", path+"/attachments", f.token, body, headers), 400)
	var id int64
	if err := f.pg.QueryRow("INSERT INTO public.program_report_attachments (report_id,filename,content) VALUES ($1,'note.log',$2) RETURNING id", report.ID, data.Bytes()).Scan(&id); err != nil {
		t.Fatal(err)
	}
	w := f.expect(t, 400, "GET", fmt.Sprintf("%s/attachments/%d", path, id), "")
	if w.Header().Get("Content-Disposition") != "" || bytes.Contains(w.Body.Bytes(), data.Bytes()) {
		t.Fatal("private bytes released")
	}
}

func TestPrivacyAuditKeepsPublicFields(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	sink, stderr := captureLogSink(t)
	const audit = "action=download program=17 reason=wrong_owner"
	log.Printf("[audit] %s https://example.invalid/?p%%61ssword=BB31_SYNTHETIC_419", audit)
	f.expect(t, 400, "POST", notesURL, `{"title":"Test","content":"device_code=BB31_SYNTHETIC_419","tags":[],"links":[]}`)
	for _, out := range []string{sinkText(sink), stderr.String()} {
		if !strings.Contains(out, audit) || !strings.Contains(out, `action="POST /api/knowledge" program=global reason=sensitive_content`) || strings.Contains(out, "BB31_SYNTHETIC_419") {
			t.Fatal("audit metadata missing or unsafe")
		}
	}
}

func TestPrivateProfileSettingsSurviveEdit(t *testing.T) {
	m, s := runtimeGuardServer(t)
	s.allowLoopbackModels = true
	fake := httptest.NewServer(http.NotFoundHandler())
	defer fake.Close()
	const marker = "BB31_SYNTHETIC_419"
	const extra = `{"client_secret":"BB31_SYNTHETIC_419"}`
	profile := &db.LLMProfile{Name: "BB31 edit", Format: "openai-responses", APIKey: "test", Model: "demo", BaseURL: fake.URL + "/v1?access_token=" + marker, ExtraBody: extra}
	id, err := m.pg.SaveProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	defer m.pg.Exec("DELETE FROM llm_profiles WHERE id=$1", id)
	dto := llmProfileDTO(profile)
	if dto.BaseURL != "__masked__" || dto.ExtraBody != "" || !dto.ExtraBodySet {
		t.Fatal("hidden fields must be distinguishable from empty settings")
	}
	w := saveProfileRequest(s, map[string]any{"id": id, "name": "BB31 after edit", "format": profile.Format, "model": "demo", "base_url": dto.BaseURL})
	saved, err := m.pg.ProfileByID(id)
	if err != nil || w.Code != 410 || strings.Contains(w.Body.String(), marker) || saved == nil || saved.ExtraBody != extra || saved.BaseURL != profile.BaseURL || saved.Name != profile.Name {
		t.Fatalf("edit lost private settings, status=%d", w.Code)
	}
}

func TestPrivateRevisionNotSilentlyRestored(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	doc, first, _, third := createDocumentHistory(t, f)
	report, _ := createReport(t, f)
	f.expect(t, 200, "PUT", report, `{"expected_revision":1,"markdown":"Current"}`)
	rev := reportHistory(t, f, report)[0]
	const private = "Cookie: sid=BB31_SYNTHETIC_419"
	f.exec(t, "UPDATE public.program_document_revisions SET markdown=$1 WHERE document_id=$2 AND revision=1", private, first.ID)
	f.exec(t, "UPDATE public.program_report_revisions SET markdown=$1 WHERE id=$2", private, rev.ID)
	for _, tc := range []struct {
		path     string
		rev      int64
		expected string
		text     string
	}{
		{doc, 1, `{"expected_revision":3}`, third.Markdown},
		{report, rev.ID, `{"expected_revision":2}`, "Current"},
	} {
		url := fmt.Sprintf("%s/revisions/%d", tc.path, tc.rev)
		if strings.Contains(f.expect(t, 200, "GET", url, "").Body.String(), "BB31_SYNTHETIC_419") {
			t.Fatal("exposed private revision")
		}
		f.expect(t, 400, "POST", url+"/restore", tc.expected)
		if w := f.expect(t, 200, "GET", tc.path+"/download", ""); w.Body.String() != tc.text {
			t.Fatal("refusal changed the head")
		}
	}
}
