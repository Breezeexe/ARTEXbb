package server

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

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
		"/api/llm/profiles":                    "BB31-profile",
		"/api/llm":                             "base_url",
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
}
