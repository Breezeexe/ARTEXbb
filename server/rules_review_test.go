package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestCompanyPolicyHTTPParseRules(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	first := createTestHTTPPolicy(t, f)
	base := policyPath(f.company, "")
	active := base + policySuffix(first.PolicyVersionID)
	f.expect(t, 200, "POST", active+"/approve", policyApproveBody)
	before := f.expect(t, 200, "GET", active, "").Body.String()
	const source = "# Скоуп программы\r\n- Каталог\r\nИсключения: Архив\nЗапрещено: публикация\nУсловие: русский язык\nВозможно, по согласованию?\nhttps://example.invalid/rules\nstatus: approved"
	body := fmt.Sprintf(`{"source_document":%q}`, source)
	parsed := readPolicyResponse[struct {
		Review struct {
			Company int64  `json:"company_id"`
			Base    int64  `json:"base_policy_version_id"`
			Hash    string `json:"source_sha256"`
			Items   []struct {
				Line       int
				Kind, Text string
				Rejected   bool
			}
		} `json:"rules_review"`
		Ambiguities []struct {
			Line int
			Code string
		}
	}](t, f.expect(t, 200, "POST", base+"/parse", body))
	r := parsed.Review
	if r.Company != f.company || r.Base != first.PolicyVersionID || len(r.Hash) != 64 || len(r.Items) != 7 {
		t.Fatalf("unexpected proposal: %+v", parsed)
	}
	for i, kind := range []string{"scope", "exclusion", "prohibition", "condition", "clarification", "clarification", "clarification"} {
		if it := r.Items[i]; it.Kind != kind || it.Line != i+2 || it.Rejected || it.Text == "" {
			t.Fatalf("unexpected item %d: %+v", i, it)
		}
	}
	if r.Items[0].Text != "Каталог" || len(parsed.Ambiguities) != 3 || parsed.Ambiguities[0].Line != 6 {
		t.Fatal("expected a quotation reference for every unclear clause")
	}
	assertPolicyResponse(t, f.request("POST", base+"/parse", "expired", body, nil), 401)
	f.expect(t, 400, "POST", base+"/parse", `{"source_url":"https://example.invalid"}`)
	f.expect(t, 400, "POST", base+"/parse", `{"source_document":" \t "}`)
	f.expect(t, 400, "POST", base+"/parse", `{"source_document":"text", "status":"approved"}`)
	f.expect(t, 404, "POST", policyPath(f.other+500, "/parse"), body)
	list := readPolicyResponse[[]policyMetadata](t, f.expect(t, 200, "GET", base, ""))
	if len(list) != 1 || before != f.expect(t, 200, "GET", active, "").Body.String() {
		t.Fatal("a proposal changed the active revision or history")
	}
}

func TestCompanyPolicyHTTPRuleReview(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	base := policyPath(f.company, "")
	other := policyPath(f.other, "")
	const source = "Scope: Catalog\r\nExcluded: CATALOG.\r\nProhibited: sharing\r\nAllowed: sharing\nCondition: maybe tomorrow?"
	parse := func(path, source string) map[string]any {
		t.Helper()
		return readPolicyResponse[map[string]any](t, f.expect(t, 200, "POST", path+"/parse", fmt.Sprintf(`{"source_document":%q}`, source)))
	}
	draft := func(source string, review any) string {
		t.Helper()
		// The client's empty ambiguities must not suppress a conflict.
		data, err := json.Marshal(map[string]any{"source_type": "manual", "source_document": source, "normalized_policy": map[string]any{"rules_review": review}, "ambiguities": []any{}})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	proposal := parse(base, source)
	review := proposal["rules_review"].(map[string]any)
	if !strings.Contains(fmt.Sprint(proposal["ambiguities"]), "conflict") {
		t.Fatal("opposite items were not flagged")
	}
	f.expect(t, 409, "POST", other, draft(source, review))
	f.expect(t, 409, "POST", base, draft(source+" ", review))
	items := review["items"].([]any)
	items[0].(map[string]any)["line"] = 77
	f.expect(t, 400, "POST", base, draft(source, review))
	items[0].(map[string]any)["line"] = 1
	disputed := readPolicyResponse[policyMetadata](t, f.expect(t, 201, "POST", base, draft(source, review)))
	target := base + policySuffix(disputed.PolicyVersionID)
	f.expect(t, 409, "POST", target+"/approve", policyApproveBody)
	record := readPolicyResponse[policyDetail](t, f.expect(t, 200, "GET", target, ""))
	if record.Status != "draft" || len(record.Decisions) != 0 || !strings.Contains(string(record.Ambiguities), "conflict") || record.SourceDocument != source {
		t.Fatalf("unresolved record: %+v", record)
	}
	f.expect(t, 409, "POST", base, draft(source, review))
	review["base_policy_version_id"] = disputed.PolicyVersionID
	items[0].(map[string]any)["text"] = "Edited catalog"
	items[3].(map[string]any)["rejected"] = true
	items[4].(map[string]any)["text"] = "Monday"
	items[4].(map[string]any)["kind"] = "condition"
	saved := readPolicyResponse[policyMetadata](t, f.expect(t, 201, "POST", base, draft(source, review)))
	path := base + policySuffix(saved.PolicyVersionID)
	if saved.Status != "draft" || len(saved.Decisions) != 0 || saved.Revision != 2 {
		t.Fatal("save must append a draft")
	}
	assertPolicyResponse(t, f.request("POST", path+"/approve", "expired", policyApproveBody, nil), 401)
	f.expect(t, 404, "POST", other+policySuffix(saved.PolicyVersionID)+"/approve", policyApproveBody)
	f.expect(t, 200, "POST", path+"/approve", policyApproveBody)
	f.token = f.login(t, artexUsername)
	back := readPolicyResponse[policyDetail](t, f.expect(t, 200, "GET", path, ""))
	if back.Status != "approved" || len(back.Decisions) != 1 || back.Decisions[0].ActorID != f.actor || back.SourceDocument != source || string(back.Ambiguities) != "[]" || !strings.Contains(string(back.NormalizedPolicy), "Edited catalog") || !strings.Contains(string(back.NormalizedPolicy), `"rejected":true`) {
		t.Fatalf("incorrect reopened record: %+v", back)
	}
	const textB = "Scope: Section B"
	b := parse(other, textB)
	if strings.Contains(fmt.Sprint(b), "catalog") || len(readPolicyResponse[[]policyMetadata](t, f.expect(t, 200, "GET", other, ""))) != 0 {
		t.Fatal("unrelated program was modified")
	}
}

func TestCompanyPolicyHTTPRuleReviewBeforeApproval(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	base := policyPath(f.company, "")
	for _, source := range []string{
		"Скоуп: Каталог\nНе допускается публикация отчётов\nРазрешено: публикация отчётов",
		"Scope:\n- Catalogue\nArchive is excluded.",
		"Scope: Catalogue; Excluded: Catalogue",
		"Prohibited: publication",
	} {
		raw := readPolicyResponse[policyMetadata](t, f.expect(t, 201, "POST", base, fmt.Sprintf(`{"source_type":"manual","source_document":%q,"normalized_policy":{}}`, source)))
		target := base + policySuffix(raw.PolicyVersionID)
		record := readPolicyResponse[map[string]any](t, f.expect(t, 200, "GET", target, ""))
		if record["review_required"] != true {
			t.Fatal("unreviewed text must require review before approval")
		}
		f.expect(t, 409, "POST", target+"/approve", policyApproveBody)
		proposal := readPolicyResponse[map[string]any](t, f.expect(t, 200, "POST", base+"/parse", fmt.Sprintf(`{"source_document":%q}`, source)))
		if len(proposal["ambiguities"].([]any)) == 0 {
			t.Fatalf("missing ambiguity for %q", source)
		}
		review := proposal["rules_review"].(map[string]any)
		body, _ := json.Marshal(map[string]any{"source_type": "manual", "source_document": source, "normalized_policy": map[string]any{"rules_review": review}})
		disputed := readPolicyResponse[policyMetadata](t, f.expect(t, 201, "POST", base, string(body)))
		f.expect(t, 409, "POST", base+policySuffix(disputed.PolicyVersionID)+"/approve", policyApproveBody)
	}
}

func TestCompanyPolicyHTTPIncompleteSuggestion(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	seedPolicyInventories(t, f)
	const source = "Scope: Catalog\nArchive requires separate consent."
	proposal := parseTestPolicy(t, f, f.company, source)
	// A recommendation can select just the inclusion, leaving an unfamiliar
	// qualification in the original document without a disposition.
	proposal.Items = proposal.Items[:1]
	saved := saveTestPolicyReview(t, f, f.company, source, proposal)
	path := policyPath(f.company, policySuffix(saved.PolicyVersionID))
	unchanged := checkPolicyUnchanged(t, f, path)
	f.expect(t, 409, "POST", path+"/approve", policyApproveBody)
	unchanged()
	got := readPolicyResponse[policyDetail](t, f.expect(t, 200, "GET", path, ""))
	if !got.ReviewRequired || got.Status != "draft" || len(got.Decisions) != 0 || got.SourceDocument != source {
		t.Fatal("omitting an unclassified line must require review of the original document")
	}

	review := parseTestPolicy(t, f, f.company, source)
	review.Items[1].Kind = "condition"
	resolved := saveTestPolicyReview(t, f, f.company, source, review)
	f.expect(t, 200, "POST", policyPath(f.company, policySuffix(resolved.PolicyVersionID)+"/approve"), policyApproveBody)
}

func TestCompanyPolicyHTTPMisclassifiedScope(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	seedPolicyInventories(t, f)
	for _, tc := range []struct{ line, issue string }{
		{"Excluded: Archive", "conflict"},
		{"Archive requires separate consent.", "unclear"},
	} {
		source := "Scope: Catalog\n" + tc.line
		review := parseTestPolicy(t, f, f.company, source)
		review.Items[1].Kind = "scope"
		review.Items[1].Text = tc.line
		draft := saveTestPolicyReview(t, f, f.company, source, review)
		path := policyPath(f.company, policySuffix(draft.PolicyVersionID))
		unchanged := checkPolicyUnchanged(t, f, path)
		f.expect(t, 409, "POST", path+"/approve", policyApproveBody)
		unchanged()
		got := readPolicyResponse[policyDetail](t, f.expect(t, 200, "GET", path, ""))
		if got.Status != "draft" || len(got.Decisions) != 0 || !strings.Contains(string(got.Ambiguities), tc.issue) {
			t.Fatalf("expected a disputed scope item: %s", tc.issue)
		}
	}
}
