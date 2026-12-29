package server

import (
	"fmt"
	"testing"
)

func saveReportRules(t *testing.T, f *policyHTTPFixture, company int64, source string) int64 {
	t.Helper()
	review := parseTestPolicy(t, f, company, source)
	// The fixture operator supplies the missing inclusion for this rules title.
	review.Items[0].Kind, review.Items[0].Text = "scope", "Каталог"
	draft := saveTestPolicyReview(t, f, company, source, review)
	if draft.CompanyID != company || draft.PolicyVersionID <= 0 || draft.Status != "draft" {
		t.Fatal("expected a new rules draft in the selected program")
	}
	return draft.PolicyVersionID
}

func approveReportRules(t *testing.T, f *policyHTTPFixture, company, version int64) {
	t.Helper()
	f.expect(t, 200, "POST", policyPath(company, policySuffix(version)+"/approve"), policyApproveBody)
}

func TestProgramReportRulesAtCreation(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	firstA := saveReportRules(t, f, f.company, "Правила А")
	firstB := saveReportRules(t, f, f.other, "Правила Б")
	approveReportRules(t, f, f.company, firstA)
	approveReportRules(t, f, f.other, firstB)

	for _, program := range []struct {
		id, original int64
		source       string
	}{
		{f.company, firstA, "Правила А"},
		{f.other, firstB, "Правила Б"},
	} {
		owner := program.id
		path := func(id int64) string { return fmt.Sprintf("%s/%d", reportsPath(owner), id) }
		deliver := agentDocument(t, f, owner)
		deliver("# Черновик\r\n\r\nТекст  \n")
		draft := newestReport(t, f, owner)
		if draft.PolicyVersionID != program.original || draft.Status != "draft" {
			t.Fatalf("program %d draft: rules %d, want %d", owner, draft.PolicyVersionID, program.original)
		}
		agentDocument(t, f, owner)("Предварительный текст")
		ready := newestReport(t, f, owner)
		ready.Markdown, ready.Revision, ready.Status = "# Готово\r\n\r\n- Пункт  \n", 2, "ready"
		ready.PolicyVersionID = program.original
		f.expect(t, 200, "PUT", path(ready.ID), `{"expected_revision":1,"markdown":"# Готово\r\n\r\n- Пункт  \n"}`)
		if got := readPolicyResponse[reportResponse](t, f.expect(t, 200, "POST", path(ready.ID)+"/ready", `{"expected_revision":2}`)); got != ready {
			t.Fatal("operator edits or readiness changed the original rules link or Markdown")
		}

		checkSaved := func(want reportResponse) {
			t.Helper()
			url := path(want.ID)
			got := readPolicyResponse[reportResponse](t, f.expect(t, 200, "GET", url, ""))
			if got != want {
				t.Fatalf("reopened report: got %+v, want %+v", got, want)
			}
			checkReportDownload(t, f.expect(t, 200, "GET", url+"/download", ""),
				fmt.Sprintf("report-%d.md", want.ID), "text/markdown; charset=utf-8", want.Markdown)
		}
		next := saveReportRules(t, f, owner, program.source+" — новая редакция")
		checkSaved(draft)
		checkSaved(ready)
		agentDocument(t, f, owner)("До утверждения")
		pending := newestReport(t, f, owner)
		if pending.PolicyVersionID != program.original {
			t.Fatal("a pending rules draft displaced the current approval")
		}

		approveReportRules(t, f, owner, next)
		deliver("Повторная доставка")
		agentDocument(t, f, owner)("После утверждения")
		current := newestReport(t, f, owner)
		if current.PolicyVersionID != next {
			t.Fatal("a new report did not use the new approval")
		}
		f.token = f.login(t, artexUsername)
		for _, report := range []reportResponse{draft, ready, pending, current} {
			checkSaved(report)
		}
		// Editing under newer rules must not relabel an existing document.
		pending.Markdown, pending.Revision = "Правка оператора", 2
		save := f.expect(t, 200, "PUT", path(pending.ID), `{"expected_revision":1,"markdown":"Правка оператора"}`)
		if got := readPolicyResponse[reportResponse](t, save); got != pending {
			t.Fatal("editing under a new approval changed the original rules link")
		}
		checkSaved(pending)
		rules := readPolicyResponse[policyDetail](t, f.expect(t, 200, "GET", policyPath(owner, policySuffix(ready.PolicyVersionID)), ""))
		if rules.SourceDocument != program.source || rules.Revision != 1 {
			t.Fatal("report audit link did not resolve to the original rules")
		}
	}
}

func TestProgramReportUnknownRulesStayUnknown(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	owner := f.company
	first := saveReportRules(t, f, owner, "Первая редакция")
	deliver := agentDocument(t, f, owner)
	deliver("До первого утверждения")
	unknown := newestReport(t, f, owner)
	approveReportRules(t, f, owner, first)
	deliver("Повторная доставка после утверждения")
	if got := newestReport(t, f, owner); got != unknown || got.PolicyVersionID != 0 {
		t.Fatal("later approval or redelivery assigned rules retroactively")
	}

	second := saveReportRules(t, f, owner, "Вторая редакция")
	approveReportRules(t, f, owner, second)
	linked := plainAgentDraft(t, f, owner, "При второй редакции")
	f.expect(t, 200, "POST", policyPath(owner, policySuffix(second)+"/revoke"), policyRevokeBody)
	gap := plainAgentDraft(t, f, owner, "После отзыва")
	if gap.PolicyVersionID != 0 {
		t.Fatal("revocation must not reinstate an older approval")
	}
	third := saveReportRules(t, f, owner, "Третья редакция")
	approveReportRules(t, f, owner, third)
	f.token = f.login(t, artexUsername)
	for _, want := range []reportResponse{unknown, linked, gap} {
		path := fmt.Sprintf("%s/%d", reportsPath(owner), want.ID)
		if got := readPolicyResponse[reportResponse](t, f.expect(t, 200, "GET", path, "")); got != want {
			t.Fatal("the original rules reference changed after revocation or reapproval")
		}
	}
	if linked.PolicyVersionID != second {
		t.Fatal("a report created before revocation must still identify the revoked rules")
	}
}
