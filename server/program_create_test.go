package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

func programDirectory(t *testing.T, f *policyHTTPFixture) []db.CompanyWithScope {
	t.Helper()
	w := f.request("GET", "/api/companies", f.token, "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("read programs: HTTP %d", w.Code)
	}
	return readPolicyResponse[[]db.CompanyWithScope](t, w)
}

func TestCreateProgramInvalidInput(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	before := programDirectory(t, f)
	for _, body := range []string{
		`{"name":"only a name"}`, `{"source_document":"only rules"}`,
		`{"name":" \u2003 ","source_document":"rules"}`, `{"name":"Bad","source_document":"\t\n"}`,
		`{"name":"Bad","source_document":"\u0000"}`, `{"name":"Bad","source_document":"\ud800"}`,
		`{"name":"Bad","source_document":"rules","status":"approved"}`,
		`{"name":"Bad","source_document":"rules","company_id":1}`,
		`{"name":"Bad","source_document":"rules","created_by":"user:1"}`,
		`{"name":"Bad","source_document":"rules","source_url":"https://example.invalid/rules"}`,
		`{"name":"Bad","name":"Repeated","source_document":"rules"}`,
		`{"name":"Bad","source_document":"rules","normalized_policy":[]}`,
		`{"name":"Bad","source_document":"rules","normalized_policy":null}`,
		`{"name":"Bad","source_document":"rules","normalized_policy":{"text":"\ud800"}}`,
		`{"name":"Bad","source_document":"rules","normalized_policy":{"other":true}}`,
		`{"name":"Bad","source_document":"rules","ambiguities":[]}`,
		`{"name":"Bad","source_document":"rules","ambiguities":null}`,
		`{"name":"Bad","source_document":"rules","ambiguities":[],"ambiguities":[]}`,
		`{"name":"` + strings.Repeat("ж", 256) + `","source_document":"rules"}`,
	} {
		f.expect(t, 400, "POST", "/api/programs", body)
	}
	f.expect(t, 413, "POST", "/api/programs", `{"name":"Big","source_document":"`+strings.Repeat("a", maxCompanyMutationBodyBytes)+`"}`)
	if !reflect.DeepEqual(before, programDirectory(t, f)) {
		t.Fatal("invalid input changed the directory")
	}
}

func TestCreateProgramAndReopenFirstDraft(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	const rules = "  Первая строка\r\nhttps://example.invalid/rules\nstatus: approved\n\n"
	body, _ := json.Marshal(map[string]string{"name": "  Программа C  ", "source_document": rules})
	before := programDirectory(t, f)
	w := f.expect(t, 201, "POST", "/api/programs", string(body))
	created := readPolicyResponse[policyMetadata](t, w)
	if created.CompanyID <= 0 || created.PolicyVersionID <= 0 || created.Revision != 1 ||
		created.Status != "draft" || len(created.Decisions) != 0 || created.CreatedBy != fmt.Sprintf("user:%d", f.actor) {
		t.Fatal("expected the operator's first draft without decisions")
	}
	rows := programDirectory(t, f)
	if len(rows) != len(before)+1 {
		t.Fatal("expected exactly one new program")
	}
	var found bool
	for _, row := range rows {
		if row.ID == created.CompanyID {
			found = true
			if row.Name != "Программа C" || len(row.Scope) != 0 {
				t.Fatal("program name changed or rules were applied as scope")
			}
		}
	}
	if !found {
		t.Fatal("program missing from directory")
	}
	base := policyPath(created.CompanyID, "")
	versions := readPolicyResponse[[]policyMetadata](t, f.expect(t, 200, "GET", base, ""))
	if len(versions) != 1 || versions[0].PolicyVersionID != created.PolicyVersionID {
		t.Fatal("expected a single revision under the new owner")
	}
	detail := readPolicyResponse[policyDetail](t, f.expect(t, 200, "GET", base+policySuffix(created.PolicyVersionID), ""))
	if detail.CompanyID != created.CompanyID || detail.SourceDocument != rules || detail.Status != "draft" ||
		detail.Revision != 1 || len(detail.Decisions) != 0 || string(detail.NormalizedPolicy) != "{}" || string(detail.Ambiguities) != "[]" {
		t.Fatal("first draft must retain the original text without interpreting it")
	}
}

func TestCreateProgramRollbackAndRetry(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	const body = `{"name":"New program","source_document":"Original rules"}`
	before := programDirectory(t, f)
	// Force the second write to fail, not the initial validation or name insert.
	f.exec(t, "ALTER TABLE public.company_policy_versions ADD CONSTRAINT reject_draft CHECK (false) NOT VALID")
	f.expect(t, 503, "POST", "/api/programs", body)
	f.exec(t, "ALTER TABLE public.company_policy_versions DROP CONSTRAINT reject_draft")
	if !reflect.DeepEqual(before, programDirectory(t, f)) {
		t.Fatal("draft failure left an owner in the directory")
	}
	created := readPolicyResponse[policyMetadata](t, f.expect(t, 201, "POST", "/api/programs", body))
	saved := programDirectory(t, f)
	if len(saved) != len(before)+1 {
		t.Fatal("retry must create exactly one program")
	}
	f.expect(t, 409, "POST", "/api/programs", body)
	f.expect(t, 409, "POST", "/api/programs", `{"name":" NEW  PROGRAM  ","source_document":"Replacement"}`)
	f.expect(t, 409, "POST", "/api/programs", `{"name":"PROGRAM A","source_document":"Existing owner"}`)
	if !reflect.DeepEqual(saved, programDirectory(t, f)) {
		t.Fatal("conflict changed the directory")
	}
	base := policyPath(created.CompanyID, "")
	versions := readPolicyResponse[[]policyMetadata](t, f.expect(t, 200, "GET", base, ""))
	if !reflect.DeepEqual(versions, []policyMetadata{created}) {
		t.Fatal("conflict changed the first revision or appended a draft")
	}
	detail := readPolicyResponse[policyDetail](t, f.expect(t, 200, "GET", base+policySuffix(created.PolicyVersionID), ""))
	if detail.SourceDocument != "Original rules" || detail.Status != "draft" {
		t.Fatal("conflict replaced the original rules")
	}
	if versions := readPolicyResponse[[]policyMetadata](t, f.expect(t, 200, "GET", policyPath(f.company, ""), "")); len(versions) != 0 {
		t.Fatal("conflict attached rules to a pre-existing program")
	}
}

func TestCreateProgramRequiresCurrentSession(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	const body = `{"name":"New program","source_document":"Original rules"}`
	before := programDirectory(t, f)
	for _, token := range []string{"", "invalid-token"} {
		assertPolicyResponse(t, f.request("POST", "/api/programs", token, body, nil), 401)
	}
	// Revoke a session already accepted by the HTTP middleware's cache.
	if ok, err := f.pg.RevokeSession(tokenJTI(t, f.s, f.token)); err != nil || !ok {
		t.Fatalf("revoke session: %v", err)
	}
	f.expect(t, 401, "POST", "/api/programs", body)
	f.token = f.login(t, artexUsername)
	if !reflect.DeepEqual(before, programDirectory(t, f)) {
		t.Fatal("rejected session created a program")
	}
	f.expect(t, 201, "POST", "/api/programs", body)
}
