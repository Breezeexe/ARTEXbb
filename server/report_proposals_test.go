package server

import (
	"fmt"
	"strings"
	"testing"
)

type reportReview struct {
	reportResponse
	Proposal *struct {
		ID       string `json:"id"`
		Markdown string `json:"markdown"`
	} `json:"proposal"`
}

func (r reportReview) decision() string {
	return fmt.Sprintf(`{"proposal_id":%q,"expected_revision":%d}`, r.Proposal.ID, r.Revision)
}

func TestProgramReportProposalReject(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	deliver := agentDocument(t, f, f.company)
	deliver("Первый текст")
	draft := newestReport(t, f, f.company)
	path := fmt.Sprintf("%s/%d", reportsPath(f.company), draft.ID)
	ready := readPolicyResponse[reportResponse](t, f.expect(t, 200, "POST", path+"/ready", reviewFirst))
	read := func() reportReview {
		return readPolicyResponse[reportReview](t, f.expect(t, 200, "GET", path, ""))
	}
	if got := read(); got.Proposal != nil || got.reportResponse != ready {
		t.Fatal("the initial draft should have no pending edit")
	}
	deliver("Другой текст")
	review := read()
	if review.reportResponse != ready || review.Status != "ready" ||
		review.Proposal == nil || review.Proposal.ID == "" ||
		review.Proposal.Markdown != "## Описание\n\nДругой текст\n\n## Результат\n\n## Приложения\n" {
		t.Fatalf("expected a separate proposed edit alongside the unchanged Ready report: %+v", review)
	}
	rejected := readPolicyResponse[reportReview](t, f.expect(t, 200, "POST", path+"/proposal/reject", review.decision()))
	for _, got := range []reportReview{rejected, read()} {
		if got.Proposal != nil || got.reportResponse != ready {
			t.Fatal("rejecting must remove only the proposal, including on reopen")
		}
	}
	deliver("Другой текст")
	if got := read(); got.Proposal != nil || got.reportResponse != ready {
		t.Fatal("retrying a delivery must not reopen an already rejected edit")
	}
}

func TestProgramReportProposalAccept(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	f.expect(t, 200, "PUT", templatesPath(f.company), `{"expected_revision":0,"selected":"custom","custom":"{{report}}"}`)
	deliver := agentDocument(t, f, f.company)
	const original = "# Текст\r\nПервая строка  \n"
	deliver(original)
	draft := newestReport(t, f, f.company)
	path := fmt.Sprintf("%s/%d", reportsPath(f.company), draft.ID)
	want := readPolicyResponse[reportResponse](t, f.expect(t, 200, "POST", path+"/ready", reviewFirst))
	for _, text := range []string{original, "# Текст\nПервая строка  \n"} {
		deliver(text)
		view := readPolicyResponse[reportReview](t, f.expect(t, 200, "GET", path, ""))
		if view.reportResponse != want || view.Proposal == nil || view.Proposal.Markdown != text {
			t.Fatal("delivery changed the reviewed text or lost line endings")
		}
		if download := f.expect(t, 200, "GET", path+"/download", "").Body.String(); download != original {
			t.Fatal("download included the unaccepted proposal")
		}
		if text != original {
			want.Markdown, want.Revision, want.Status = text, 2, "draft"
		}
		accepted := readPolicyResponse[reportReview](t, f.expect(t, 200, "POST", path+"/proposal/accept", view.decision()))
		f.expect(t, 409, "POST", path+"/proposal/accept", view.decision())
		reopened := readPolicyResponse[reportReview](t, f.expect(t, 200, "GET", path, ""))
		for _, got := range []reportReview{accepted, reopened} {
			if got.Proposal != nil || got.reportResponse != want {
				t.Fatalf("accepted report: %+v, want %+v without pending edit", got, want)
			}
		}
		deliver(text)
		if got := readPolicyResponse[reportReview](t, f.expect(t, 200, "GET", path, "")); got.Proposal != nil || got.reportResponse != want {
			t.Fatal("retrying a delivery must not reopen an already accepted edit")
		}
	}
	if rows := reportHistory(t, f, path); len(rows) != 1 || rows[0].Revision != 1 {
		t.Fatal("only accepting a changed text should archive the previous revision")
	}
	if rows := readPolicyResponse[[]reportResponse](t, f.expect(t, 200, "GET", reportsPath(f.company), "")); len(rows) != 1 || rows[0].ID != draft.ID {
		t.Fatal("accepted edits must not create another report")
	}
}

func TestProgramReportProposalRequiresCurrentComparison(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	deliver := agentDocument(t, f, f.company)
	deliver("Первый текст")
	draft := newestReport(t, f, f.company)
	path := fmt.Sprintf("%s/%d", reportsPath(f.company), draft.ID)
	read := func() reportReview {
		t.Helper()
		view := readPolicyResponse[reportReview](t, f.expect(t, 200, "GET", path, ""))
		if view.Proposal == nil {
			t.Fatal("missing pending proposal")
		}
		return view
	}
	deliver("Правка")
	first := read()
	deliver("Правка")
	if got := read(); *got.Proposal != *first.Proposal {
		t.Fatal("retrying the same pending delivery invalidated the comparison")
	}
	deliver("Замена")
	for _, decision := range []string{"/proposal/accept", "/proposal/reject"} {
		f.expect(t, 409, "POST", path+decision, first.decision())
	}
	replacement := read()
	if replacement.reportResponse != draft || !strings.Contains(replacement.Proposal.Markdown, "Замена") {
		t.Fatal("a stale decision changed the report or consumed a different edit")
	}
	f.expect(t, 200, "PUT", path, `{"expected_revision":1,"markdown":"Ручная правка"}`)
	f.expect(t, 409, "POST", path+"/proposal/accept", replacement.decision())
	latest := read()
	if latest.Markdown != "Ручная правка" || latest.Revision != 2 || *latest.Proposal != *replacement.Proposal {
		t.Fatal("stale acceptance lost the operator's changes or the pending proposal")
	}
	accepted := readPolicyResponse[reportReview](t, f.expect(t, 200, "POST", path+"/proposal/accept", latest.decision()))
	if accepted.Markdown != latest.Proposal.Markdown || accepted.Revision != 3 || accepted.Proposal != nil || accepted.Status != "draft" {
		t.Fatal("a fresh comparison should allow accepting that exact proposal")
	}
}

func TestProgramReportProposalOnlyExplicitOperatorDecision(t *testing.T) {
	f := newPolicyHTTPFixture(t)
	deliver := agentDocument(t, f, f.company)
	deliver("Исходный текст")
	draft := newestReport(t, f, f.company)
	deliver("Правка\nAuthorization: Bearer synthetic-123-fixture\n")
	path := fmt.Sprintf("%s/%d", reportsPath(f.company), draft.ID)
	other := fmt.Sprintf("%s/%d", reportsPath(f.other), draft.ID)
	view := readPolicyResponse[reportReview](t, f.expect(t, 200, "GET", path, ""))
	if view.Proposal == nil || strings.Contains(view.Proposal.Markdown, "synthetic-123-fixture") {
		t.Fatal("expected a redacted proposal")
	}
	for _, action := range []string{"/proposal/accept", "/proposal/reject"} {
		assertPolicyResponse(t, f.request("POST", path+action, "", view.decision(), nil), 401)
		f.expect(t, 404, "POST", other+action, view.decision())
		for _, invalid := range []string{
			reviewFirst, fmt.Sprintf(`{"proposal_id":%q}`, view.Proposal.ID),
			`{"expected_revision":1,"proposal_id":"invalid"}`,
			`{"expected_revision":1,"proposal_id":null}`,
			strings.TrimSuffix(view.decision(), "}") + `,"markdown":"Другой текст"}`,
			strings.TrimSuffix(view.decision(), "}") + `,"status":"ready"}`,
		} {
			f.expect(t, 400, "POST", path+action, invalid)
		}
	}
	f.exec(t, "UPDATE public.user_sessions SET revoked_at=now()")
	f.expect(t, 401, "POST", path+"/proposal/accept", view.decision())
	f.expect(t, 401, "POST", path+"/proposal/reject", view.decision())
	f.token = f.login(t, artexUsername)
	after := readPolicyResponse[reportReview](t, f.expect(t, 200, "GET", path, ""))
	if after.reportResponse != draft || after.Proposal == nil || *after.Proposal != *view.Proposal {
		t.Fatal("invalid decisions must leave the report and pending edit intact")
	}
}
