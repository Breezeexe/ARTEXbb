package server

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

func confirmProgram(id int64) string {
	return fmt.Sprintf(`{"confirm_program_id":%d}`, id)
}

func TestProgramDeleteRequiresConfirmation(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	path := fmt.Sprintf("/api/companies/%d", f.company)
	for _, body := range []string{
		"", "{}", "null", `{"delete_assets":true}`, confirmProgram(f.other),
		`{"confirm_program_id":null}`, `{"confirm_program_id":1,"confirm_program_id":1}`,
		confirmProgram(f.company) + "{}",
		fmt.Sprintf(`{"confirm_program_id":%d,"delete_assets":true}`, f.company),
	} {
		f.expect(t, 400, "DELETE", path, body)
	}
	f.expect(t, 400, "DELETE", path+"?delete_assets=true", confirmProgram(f.company))
	if got := f.request("GET", path, f.token, "", nil); got.Code != 200 {
		t.Fatal("unconfirmed deletion changed the directory")
	}
	f.expect(t, 200, "DELETE", path, confirmProgram(f.company))
	f.expect(t, 404, "DELETE", path, confirmProgram(f.company))
	if got := f.request("GET", path, f.token, "", nil); got.Code != 404 {
		t.Fatal("confirmed deletion left the program accessible")
	}
}

// A standalone local report can outlive its source (0055). Build that
// starting state without creating or running an agent, then use the API.
func programMaterials(t *testing.T, f *policyHTTPFixture, id int64, label string) []string {
	t.Helper()
	docs := documentsPath(id)
	created := readPolicyResponse[documentResponse](t, f.expect(t, 201, "POST", docs,
		fmt.Sprintf(`{"title":"Notes %s","markdown":"First %s"}`, label, label)))
	doc := fmt.Sprintf("%s/%d", docs, created.ID)
	f.expect(t, 200, "PUT", doc, fmt.Sprintf(`{"title":"Notes %s","markdown":"Second %s","expected_revision":1}`, label, label))
	f.expect(t, 200, "PUT", templatesPath(id),
		fmt.Sprintf(`{"expected_revision":0,"selected":"custom","custom":"Template %s"}`, label))
	f.exec(t, "INSERT INTO public.program_reports(company_id, markdown) VALUES ($1, $2)", id, "Original "+label)
	report := fmt.Sprintf("%s/%d", reportsPath(id), newestReport(t, f, id).ID)
	f.expect(t, 200, "PUT", report, fmt.Sprintf(`{"expected_revision":1,"markdown":"Report %s"}`, label))
	f.expect(t, 200, "POST", report+"/ready", `{"expected_revision":2}`)
	history := reportHistory(t, f, report)
	if len(history) != 1 {
		t.Fatal("expected a previous report revision")
	}
	body, headers := uploadBody(t, "notes.txt", "attachment "+label)
	w := f.request("POST", report+"/attachments", f.token, body, headers)
	assertPolicyResponse(t, w, 201)
	file := readPolicyResponse[attachmentResponse](t, w)
	return []string{
		docs, doc, doc + "/download", doc + "/revisions/1", templatesPath(id),
		reportsPath(id), report, report + "/download", report + "/revisions",
		fmt.Sprintf("%s/revisions/%d", report, history[0].ID),
		report + "/attachments", fmt.Sprintf("%s/attachments/%d", report, file.ID),
	}
}

func snapshotMaterials(t *testing.T, f *policyHTTPFixture, paths []string) map[string]string {
	t.Helper()
	snapshot := make(map[string]string)
	for _, path := range paths {
		snapshot[path] = f.expect(t, 200, "GET", path, "").Body.String()
	}
	return snapshot
}

func checkMaterials(t *testing.T, f *policyHTTPFixture, before map[string]string) {
	t.Helper()
	for path, content := range before {
		if got := f.expect(t, 200, "GET", path, "").Body.String(); got != content {
			t.Errorf("content changed at %s", path)
		}
	}
}

func TestProgramDeleteOnlySelectedMaterials(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	a := programMaterials(t, f, f.company, "A")
	b := programMaterials(t, f, f.other, "B")
	note := readPolicyResponse[noteResponse](t, f.expect(t, 201, "POST", notesURL,
		`{"title":"Shared","content":"Общая запись","tags":["shared"],"links":[]}`))
	kept := snapshotMaterials(t, f, append(b, notesURL, fmt.Sprintf("%s/%d", notesURL, note.ID)))
	snapshotMaterials(t, f, a) // Every old link must work before deletion.
	before := programDirectory(t, f)
	path := fmt.Sprintf("/api/companies/%d", f.company)
	w := f.expect(t, 200, "DELETE", path, confirmProgram(f.company))
	result := readPolicyResponse[map[string]int](t, w)
	if result["deleted"] != 1 || result["assets_deleted"] != 0 || len(result) != 2 {
		t.Fatalf("unexpected result: %v", result)
	}
	f.token = f.login(t, artexUsername)
	for _, url := range a {
		f.expect(t, 404, "GET", url, "")
	}
	checkMaterials(t, f, kept)
	if after := programDirectory(t, f); len(after) != 1 || !reflect.DeepEqual(after[0], before[1]) {
		t.Fatal("the directory did not retain only program B unchanged")
	}
	catalog := readPolicyResponse[struct {
		Programs []struct{ ID int64 }
		Reports  []reportResponse
	}](t, f.expect(t, 200, "GET", "/api/reports", ""))
	if len(catalog.Programs) != 1 || catalog.Programs[0].ID != f.other ||
		len(catalog.Reports) != 1 || catalog.Reports[0].CompanyID != f.other {
		t.Fatal("report catalog did not retain only program B and its report")
	}
}

func TestProgramDeleteProtectedHistory(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	policy := createTestHTTPPolicy(t, f)
	rules := policyPath(f.company, policySuffix(policy.PolicyVersionID))
	path := fmt.Sprintf("/api/companies/%d", f.company)
	materials := append(programMaterials(t, f, f.company, "A"), rules, "/api/reports")
	materials = append(materials, programMaterials(t, f, f.other, "B")...)
	for _, state := range []string{"draft", "approved", "revoked"} {
		switch state {
		case "approved":
			f.expect(t, 200, "POST", rules+"/approve", policyApproveBody)
		case "revoked":
			f.expect(t, 200, "POST", rules+"/revoke", policyRevokeBody)
		}
		before := snapshotMaterials(t, f, materials)
		w := f.expect(t, 409, "DELETE", path, confirmProgram(f.company))
		if !strings.Contains(w.Body.String(), "policy history") || strings.Contains(w.Body.String(), policyDocumentMarker) {
			t.Fatalf("missing or unsafe reason for protected %s", state)
		}
		checkMaterials(t, f, before)
	}
}

func TestProgramDeleteKeepsOwnedHistory(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	// A persisted task owner is distinct from a removable legacy task label.
	report, _ := createReport(t, f)
	b := programMaterials(t, f, f.other, "B")
	f.exec(t, `INSERT INTO public.rsi_lessons(dedupe_key,kind,cue,action,company_id)
VALUES ('local', 'positive', 'cue', 'action', $1)`, f.other)
	before := snapshotMaterials(t, f, append(b, report, "/api/reports"))
	for _, id := range []int64{f.company, f.other} {
		w := f.expect(t, 409, "DELETE", fmt.Sprintf("/api/companies/%d", id), confirmProgram(id))
		if !strings.Contains(w.Body.String(), "history") {
			t.Fatal("no explanation of protected history")
		}
	}
	checkMaterials(t, f, before)
}

// A deferred trigger fails the first COMMIT after the owner and all children
// have been deleted. Sequence increments survive a transaction rollback.
func failFirstProgramDelete(t *testing.T, f *policyHTTPFixture) {
	t.Helper()
	f.exec(t, `
CREATE SEQUENCE fail_first_delete;
CREATE FUNCTION reject_first_delete() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	IF nextval('fail_first_delete') = 1 THEN
		RAISE EXCEPTION 'private fixture failure';
	END IF;
	RETURN OLD;
END $$;
CREATE CONSTRAINT TRIGGER reject_delete AFTER DELETE ON public.companies
DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_first_delete();`)
}

func TestProgramDeleteRollback(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	a := programMaterials(t, f, f.company, "A")
	b := programMaterials(t, f, f.other, "B")
	path := fmt.Sprintf("/api/companies/%d", f.company)
	failFirstProgramDelete(t, f)
	before := snapshotMaterials(t, f, append(append(a, b...), "/api/reports"))
	directory := programDirectory(t, f)
	w := f.expect(t, 503, "DELETE", path, confirmProgram(f.company))
	if strings.Contains(w.Body.String(), "private fixture") {
		t.Fatal("returned database diagnostics")
	}
	f.token = f.login(t, artexUsername)
	checkMaterials(t, f, before)
	if !reflect.DeepEqual(programDirectory(t, f), directory) {
		t.Fatal("failed commit changed the directory")
	}
	f.expect(t, 200, "DELETE", path, confirmProgram(f.company))
}

func TestProgramDeleteRequiresLiveOperator(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	a := programMaterials(t, f, f.company, "A")
	path, body := fmt.Sprintf("/api/companies/%d", f.company), confirmProgram(f.company)
	before := snapshotMaterials(t, f, a)
	assertPolicyResponse(t, f.request("DELETE", path, "", body, nil), 401)
	f.exec(t, "UPDATE public.user_sessions SET revoked_at=now()")
	f.expect(t, 401, "DELETE", path, body)
	f.token = f.login(t, artexUsername)
	f.exec(t, "INSERT INTO public.users(username) VALUES ('another-operator')")
	f.expect(t, 403, "DELETE", path, body)
	f.exec(t, "UPDATE public.users SET disabled_at=now() WHERE username='another-operator'")
	checkMaterials(t, f, before)
}

func TestProgramDeletePreservesSharedAsset(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	f.exec(t, `INSERT INTO public.assets(type, domain, company_id) VALUES ('root_domain','shared.invalid',$1)`, f.company)
	asset := func() db.Asset {
		t.Helper()
		w := f.request("GET", "/api/assets?type=root_domain", f.token, "", nil)
		got := readPolicyResponse[struct{ Assets []db.Asset }](t, w)
		if w.Code != 200 || len(got.Assets) != 1 {
			t.Fatal("expected one shared asset in the catalog")
		}
		return got.Assets[0]
	}
	before := asset()
	f.expect(t, 200, "DELETE", fmt.Sprintf("/api/companies/%d", f.company), confirmProgram(f.company))
	if got := asset(); got.ID != before.ID || got.Domain != "shared.invalid" || got.CompanyID != nil {
		t.Fatal("deletion must only detach the asset from the deleted owner")
	}
}

func TestProgramDeleteRetainedChats(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	// 0062 retires the API and drops only empty chat tables. Exercise the
	// upgrade case with the actual prior schema; there is no longer a chat
	// endpoint to check the retained messages and memory after deletion.
	schema, err := os.ReadFile("../db/migrations/0058_program_chats.sql")
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, string(schema))
	for _, id := range []int64{f.company, f.other} {
		f.exec(t, `WITH c AS (INSERT INTO public.program_chats(company_id,title) VALUES ($1,'chat') RETURNING id)
INSERT INTO public.program_chat_turns(chat_id,revision,user_text,assistant_text,remember)
SELECT id,1,'question','answer',true FROM c`, id)
	}
	f.expect(t, 200, "DELETE", fmt.Sprintf("/api/companies/%d", f.company), confirmProgram(f.company))
	var chats, turns, kept int
	err = f.pg.QueryRow(`SELECT (SELECT count(*) FROM public.program_chats),
(SELECT count(*) FROM public.program_chat_turns), count(*)
FROM public.program_chats c JOIN public.program_chat_turns t ON c.id=t.chat_id
WHERE c.company_id=$1 AND t.remember AND t.user_text='question' AND t.assistant_text='answer'`, f.other).Scan(&chats, &turns, &kept)
	if err != nil || chats != 1 || turns != 1 || kept != 1 {
		t.Fatalf("want only B's chat and remembered turn, got %d/%d/%d: %v", chats, turns, kept, err)
	}
}

func TestProgramDeletePreservesSharedTaskApprovals(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	f.s.m.tasks = make(map[string]*Task)
	f.s.m.assets = f.pg.Assets()
	ids := []int64{f.company, f.other}
	task, err := f.s.m.CreateTaskWithOptions("Shared", "Two programs", db.TaskCreateOptions{CompanyIDs: ids})
	if err != nil {
		t.Fatal(err)
	}
	scope := "/api/tasks/" + task.ID + "/scope"
	read := func() string {
		t.Helper()
		w := f.request("GET", scope, f.token, "", nil)
		if w.Code != 200 {
			t.Fatalf("read shared task: HTTP %d", w.Code)
		}
		return w.Body.String()
	}
	before := read()
	f.expect(t, 409, "DELETE", fmt.Sprintf("/api/companies/%d", f.company), confirmProgram(f.company))
	if read() != before || !reflect.DeepEqual(taskDTO(task, "created").CompanyIDs, ids) {
		t.Fatal("refusal changed the shared task's approvals or live program list")
	}
}
