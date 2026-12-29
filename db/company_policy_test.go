package db

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

const policyTestDocument = "policy document with private marker: TEST-POLICY-DO-NOT-ECHO"

// Exercise the SQL invariants for arbitrary actors and historical opaque
// documents without exposing an actor-only decision API in production.
func (s *CompanyStore) insertTestApproval(ref ProgramPolicyRef, actorID int64, reason string) error {
	return s.policyStore().insertPolicyDecision(ref, ProgramPolicyApproved, actorID, reason)
}

func (s *CompanyStore) insertTestRevocation(ref ProgramPolicyRef, actorID int64, reason string) error {
	return s.policyStore().insertPolicyDecision(ref, ProgramPolicyRevoked, actorID, reason)
}

func policyTestDB(t *testing.T, suffix string) *DB {
	t.Helper()
	d, err := Open(scratchDSN(t, suffix))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func policyTestCompany(t *testing.T, d *DB, name string) int64 {
	t.Helper()
	id, err := d.Companies().UpsertByName(name)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func policyTestActor(t *testing.T, d *DB, name string) int64 {
	t.Helper()
	var id int64
	if err := d.QueryRow(`INSERT INTO users(username) VALUES ($1) RETURNING id`, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func policyTestDraft() PolicyDraft {
	return PolicyDraft{
		VersionLabel: "2026-12", SourceType: "manual", SourceURL: "https://example.invalid/rules",
		SourceDocument: policyTestDocument, CreatedBy: "creator",
		NormalizedPolicy: json.RawMessage(`{"status":"approved","nested":{"z":2,"a":9007199254740993}}`),
		Ambiguities:      json.RawMessage(`[{"rule":"unspecified","class":"example"}]`),
	}
}

func createTestPolicy(t *testing.T, s *CompanyStore, companyID int64, draft PolicyDraft) *PolicyVersion {
	t.Helper()
	p, err := s.CreatePolicyDraft(companyID, draft)
	if err != nil {
		t.Fatal(err)
	}
	if p == nil || p.Status != ProgramPolicyDraft || p.CompanyID != companyID ||
		p.PolicyVersionID <= 0 || p.CreatedAt.IsZero() || len(p.Decisions) != 0 {
		t.Fatal("expected a stored draft with no lifecycle decisions")
	}
	return p
}

func getTestPolicy(t *testing.T, s *CompanyStore, companyID, id int64) *PolicyVersion {
	t.Helper()
	p, err := s.GetPolicyVersion(companyID, id)
	if err != nil {
		t.Fatal(err)
	}
	if p == nil {
		t.Fatal("expected stored policy")
	}
	return p
}

func TestCompanyPolicyDraftRevisionsAndHash(t *testing.T) {
	d := policyTestDB(t, "pol_draft")
	s := d.Companies()
	a := policyTestCompany(t, d, "company-a")
	b := policyTestCompany(t, d, "company-b")
	draft := policyTestDraft()
	p1 := createTestPolicy(t, s, a, draft)

	// A status-looking field in policy content is inert.
	run := AutonomousRunRef{Version: ProgramContractVersion, TaskID: 1, CompanyID: a, PolicyVersionID: p1.PolicyVersionID}
	if err := run.ValidateBinding(p1.ProgramPolicyRef, nil); err == nil {
		t.Fatal("draft passed the approved-policy reference contract")
	}
	refetched := getTestPolicy(t, s, a, p1.PolicyVersionID)
	if refetched.SourceDocument != draft.SourceDocument || refetched.SourceURL != draft.SourceURL ||
		refetched.VersionLabel != draft.VersionLabel || refetched.SourceType != draft.SourceType ||
		refetched.CreatedBy != draft.CreatedBy || refetched.ContentSHA256 != p1.ContentSHA256 ||
		!strings.Contains(string(refetched.NormalizedPolicy), "9007199254740993") ||
		!strings.Contains(string(refetched.Ambiguities), "unspecified") {
		t.Fatal("stored draft did not round-trip its content and provenance")
	}
	if digest, err := hex.DecodeString(p1.ContentSHA256); err != nil || len(digest) != 32 {
		t.Fatal("digest is not hex-encoded SHA-256")
	}

	draft.NormalizedPolicy = json.RawMessage(`{ "nested" : { "a" : 9007199254740993, "z" : 2 }, "status":"approved" }`)
	draft.Ambiguities = json.RawMessage(`[ { "class": "example", "rule": "unspecified" } ]`)
	p2 := createTestPolicy(t, s, a, draft)
	if p1.ContentSHA256 != p2.ContentSHA256 {
		t.Fatal("JSON key order or whitespace changed the digest")
	}
	draft.NormalizedPolicy = json.RawMessage(`{"status":"approved","nested":{"z":2,"a":9007199254740992}}`)
	p3 := createTestPolicy(t, s, a, draft)
	if p3.ContentSHA256 == p2.ContentSHA256 {
		t.Fatal("changing policy content did not change digest")
	}
	other := createTestPolicy(t, s, b, draft)
	if p1.Revision != 1 || p2.Revision != 2 || p3.Revision != 3 || other.Revision != 1 {
		t.Fatalf("revisions: got %d,%d,%d and %d; want 1,2,3 and 1", p1.Revision, p2.Revision, p3.Revision, other.Revision)
	}

	list, err := s.ListPolicyVersions(a)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 || list[0].PolicyVersionID != p3.PolicyVersionID ||
		list[1].PolicyVersionID != p2.PolicyVersionID || list[2].PolicyVersionID != p1.PolicyVersionID ||
		list[2].ContentSHA256 != p1.ContentSHA256 {
		t.Fatal("list must return only the selected company's unchanged revisions, newest first")
	}
	list, err = s.ListPolicyVersions(b)
	if err != nil || len(list) != 1 || list[0].PolicyVersionID != other.PolicyVersionID {
		t.Fatal("other company list contained unexpected revisions")
	}
}

func TestCompanyPolicyLifecycle(t *testing.T) {
	d := policyTestDB(t, "pol_life")
	s := d.Companies()
	a := policyTestCompany(t, d, "company-a")
	b := policyTestCompany(t, d, "company-b")
	approver := policyTestActor(t, d, "approver")
	revoker := policyTestActor(t, d, "revoker")
	p := createTestPolicy(t, s, a, policyTestDraft())
	draft := p.ProgramPolicyRef
	if err := s.insertTestRevocation(draft, approver, "unexpected"); err == nil {
		t.Fatal("draft could be revoked")
	}

	if other, err := s.GetPolicyVersion(b, p.PolicyVersionID); other != nil || !errors.Is(err, ErrPolicyNotFound) {
		t.Fatalf("cross-company Get error = %v, want ErrPolicyNotFound and no row", err)
	}
	foreign := draft
	foreign.CompanyID = b
	if err := s.insertTestApproval(foreign, approver, "other company"); !errors.Is(err, ErrPolicyNotFound) {
		t.Fatalf("cross-company Approve error = %v, want ErrPolicyNotFound", err)
	}

	if err := s.insertTestApproval(draft, approver, "reviewed original"); err != nil {
		t.Fatal(err)
	}
	if err := s.insertTestApproval(draft, approver, "reviewed original"); !errors.Is(err, ErrPolicyConflict) {
		t.Fatalf("repeated approval error = %v, want ErrPolicyConflict", err)
	}
	approved := getTestPolicy(t, s, a, p.PolicyVersionID)
	if approved.Status != ProgramPolicyApproved || len(approved.Decisions) != 1 {
		t.Fatal("approval did not record exactly one decision and its status")
	}

	foreign.Status = ProgramPolicyApproved
	if err := s.insertTestRevocation(foreign, revoker, "other company"); !errors.Is(err, ErrPolicyNotFound) {
		t.Fatalf("cross-company Revoke error = %v, want ErrPolicyNotFound", err)
	}
	if err := s.insertTestRevocation(draft, revoker, "stale state"); err == nil {
		t.Fatal("revocation accepted a stale expected status")
	}
	if err := s.insertTestRevocation(approved.ProgramPolicyRef, revoker, "superseded rules"); err != nil {
		t.Fatal(err)
	}
	if err := s.insertTestRevocation(approved.ProgramPolicyRef, revoker, "superseded rules"); !errors.Is(err, ErrPolicyConflict) {
		t.Fatalf("repeated revocation error = %v, want ErrPolicyConflict", err)
	}

	revoked := getTestPolicy(t, s, a, p.PolicyVersionID)
	if revoked.Status != ProgramPolicyRevoked || revoked.ContentSHA256 != p.ContentSHA256 ||
		len(revoked.Decisions) != 2 {
		t.Fatal("revocation did not preserve digest and both decisions")
	}
	for i, want := range []struct {
		status, reason string
		actor          int64
	}{
		{ProgramPolicyApproved, "reviewed original", approver},
		{ProgramPolicyRevoked, "superseded rules", revoker},
	} {
		got := revoked.Decisions[i]
		if got.Status != want.status || got.ActorID != want.actor || got.Reason != want.reason ||
			got.DecidedAt.Before(revoked.CreatedAt) || (i > 0 && got.DecidedAt.Before(revoked.Decisions[i-1].DecidedAt)) {
			t.Fatalf("decision %d does not preserve lifecycle provenance", i)
		}
	}
	fakeDraft := revoked.ProgramPolicyRef
	fakeDraft.Status = ProgramPolicyDraft
	if err := s.insertTestApproval(fakeDraft, approver, "approval after revoke"); !errors.Is(err, ErrPolicyConflict) {
		t.Fatalf("terminal policy approval error = %v, want ErrPolicyConflict", err)
	}
	changed := policyTestDraft()
	changed.SourceDocument += " revised"
	replacement := createTestPolicy(t, s, a, changed)
	if replacement.Revision != p.Revision+1 || replacement.ContentSHA256 == p.ContentSHA256 ||
		getTestPolicy(t, s, a, p.PolicyVersionID).Status != ProgramPolicyRevoked {
		t.Fatal("changing content did not create an independent draft")
	}
}

func TestCompanyPolicyValidation(t *testing.T) {
	d := policyTestDB(t, "pol_valid")
	s := d.Companies()
	company := policyTestCompany(t, d, "company-a")
	for _, input := range []struct {
		name, normalized string
	}{
		{"malformed JSON", `{"TEST-POLICY-DO-NOT-ECHO":`},
		{"non-object JSON", `["TEST-POLICY-DO-NOT-ECHO"]`},
		{"invalid JSONB scalar", `{"TEST-POLICY-DO-NOT-ECHO":"\u0000"}`},
	} {
		t.Run(input.name, func(t *testing.T) {
			draft := policyTestDraft()
			draft.NormalizedPolicy = json.RawMessage(input.normalized)
			if p, err := s.CreatePolicyDraft(company, draft); p != nil || err == nil ||
				strings.Contains(err.Error(), "TEST-POLICY-DO-NOT-ECHO") {
				t.Fatal("invalid draft must fail without exposing input in the error")
			}
		})
	}
	missingCreator := policyTestDraft()
	missingCreator.CreatedBy = ""
	if p, err := s.CreatePolicyDraft(company, missingCreator); p != nil || err == nil {
		t.Fatal("draft accepted missing creator identity")
	}
	actor := policyTestActor(t, d, "disabled")
	if _, err := d.Exec(`UPDATE users SET disabled_at = now() WHERE id = $1`, actor); err != nil {
		t.Fatal(err)
	}
	p := createTestPolicy(t, s, company, policyTestDraft())
	if p.Revision != 1 {
		t.Fatal("rejected draft consumed a revision")
	}
	for _, badActor := range []int64{0, actor, actor + 100} {
		if err := s.insertTestApproval(p.ProgramPolicyRef, badActor, "not authorized"); err == nil {
			t.Fatalf("approval accepted invalid actor ID %d", badActor)
		}
	}
	got := getTestPolicy(t, s, company, p.PolicyVersionID)
	if got.Status != ProgramPolicyDraft || len(got.Decisions) != 0 {
		t.Fatal("invalid actor changed policy")
	}
	valid := policyTestActor(t, d, "operator")
	if err := s.insertTestApproval(got.ProgramPolicyRef, valid, "reviewed original"); err != nil {
		t.Fatal(err)
	}
	approved := getTestPolicy(t, s, company, p.PolicyVersionID)
	if _, err := d.Exec(`UPDATE users SET disabled_at = now() WHERE id = $1`, valid); err != nil {
		t.Fatal(err)
	}
	if err := s.insertTestApproval(got.ProgramPolicyRef, valid, "reviewed original"); !errors.Is(err, ErrPolicyConflict) {
		t.Fatal("repeat must be a conflict even after the operator is disabled")
	}
	if err := s.insertTestRevocation(approved.ProgramPolicyRef, 0, "missing operator"); err == nil {
		t.Fatal("revocation accepted missing actor ID")
	}
	got = getTestPolicy(t, s, company, p.PolicyVersionID)
	if got.Status != ProgramPolicyApproved || len(got.Decisions) != 1 {
		t.Fatal("revocation without an actor changed policy")
	}
}

func TestCompanyPolicyConcurrentDraftAndDecisions(t *testing.T) {
	d := policyTestDB(t, "pol_conc")
	s := d.Companies()
	company := policyTestCompany(t, d, "company")
	operator := policyTestActor(t, d, "operator")
	const writers = 8
	type draftResult struct {
		p   *PolicyVersion
		err error
	}

	start := make(chan struct{})
	done := make(chan draftResult, writers)
	for i := 0; i < writers; i++ {
		go func() {
			<-start
			p, err := s.CreatePolicyDraft(company, policyTestDraft())
			done <- draftResult{p, err}
		}()
	}
	close(start)
	seen := map[int64]bool{}
	var ref ProgramPolicyRef
	for i := 0; i < writers; i++ {
		got := <-done
		if got.err != nil {
			t.Fatal(got.err)
		}
		if got.p == nil || got.p.Status != ProgramPolicyDraft || got.p.Revision <= 0 ||
			got.p.Revision > writers || seen[got.p.Revision] {
			t.Fatal("concurrent drafts did not yield unique sequential draft revisions")
		}
		seen[got.p.Revision] = true
		ref = got.p.ProgramPolicyRef
	}

	raceTransitions := func(transition func(ProgramPolicyRef, int64, string) error) {
		t.Helper()
		expected := ref
		start := make(chan struct{})
		out := make(chan error, writers)
		for i := 0; i < writers; i++ {
			go func() {
				<-start
				out <- transition(expected, operator, "operator decision")
			}()
		}
		close(start)
		wins, conflicts := 0, 0
		for i := 0; i < writers; i++ {
			switch err := <-out; {
			case err == nil:
				wins++
			case errors.Is(err, ErrPolicyConflict):
				conflicts++
			default:
				t.Errorf("unexpected transition result: %v", err)
			}
		}
		if wins != 1 || conflicts != writers-1 {
			t.Fatalf("concurrent transition wins=%d conflicts=%d, want 1 and %d", wins, conflicts, writers-1)
		}
	}

	raceTransitions(s.insertTestApproval)
	approved := getTestPolicy(t, s, company, ref.PolicyVersionID)
	if approved.Status != ProgramPolicyApproved || len(approved.Decisions) != 1 {
		t.Fatal("concurrent approvals did not produce exactly one approval")
	}
	ref = approved.ProgramPolicyRef
	raceTransitions(s.insertTestRevocation)
	revoked := getTestPolicy(t, s, company, ref.PolicyVersionID)
	if revoked.Status != ProgramPolicyRevoked || len(revoked.Decisions) != 2 {
		t.Fatal("concurrent revocations did not produce exactly one revocation")
	}
}

func TestCompanyPolicySQLInvariants(t *testing.T) {
	d := policyTestDB(t, "pol_sql")
	s := d.Companies()
	a := policyTestCompany(t, d, "company-a")
	b := policyTestCompany(t, d, "company-b")
	actor := policyTestActor(t, d, "operator")
	p := createTestPolicy(t, s, a, policyTestDraft())

	reject := func(code, query string, args ...any) {
		t.Helper()
		_, err := d.Exec(query, args...)
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != code {
			t.Fatalf("expected SQLSTATE %s for %s, got %v", code, query, err)
		}
	}
	rejectRestrictedDelete := func(constraint, query string, id int64) {
		t.Helper()
		_, err := d.Exec(query, id)
		var pg *pgconn.PgError
		// PostgreSQL 18 reports RESTRICT violations as 23001 instead of 23503.
		if !errors.As(err, &pg) || (pg.Code != "23503" && pg.Code != "23001") || pg.ConstraintName != constraint {
			t.Fatalf("expected SQLSTATE 23503 or 23001 for %s from %s, got %v", query, constraint, err)
		}
	}
	const insert = `INSERT INTO company_policy_decisions
		(company_id, policy_version_id, status, actor_id, reason) VALUES ($1,$2,$3,$4,$5)`
	reject("23503", insert, b, p.PolicyVersionID, "approved", actor, "wrong company")
	reject("23514", insert, a, p.PolicyVersionID, "approved", actor, "\t ")
	reject("23514", insert, a, p.PolicyVersionID, "approved", nil, "no operator")
	for _, status := range []string{"draft", "active", "revoked"} {
		reject("23514", insert, a, p.PolicyVersionID, status, actor, "invalid state")
	}
	ref := p.ProgramPolicyRef
	ref.Status = ProgramPolicyApproved
	if err := s.insertTestRevocation(ref, actor, "invented approval"); !errors.Is(err, ErrPolicyConflict) {
		t.Fatalf("fabricated prior status: %v", err)
	}
	ref = p.ProgramPolicyRef
	ref.Version++
	if err := s.insertTestApproval(ref, actor, "wrong format"); !errors.Is(err, ErrPolicyConflict) {
		t.Fatalf("invalid reference version: %v", err)
	}
	for i, status := range []string{"draft", "approved", "revoked"} {
		if i > 0 {
			if _, err := d.Exec(insert, a, p.PolicyVersionID, status, actor, "reviewed"); err != nil {
				t.Fatal(err)
			}
			reject("23505", insert, a, p.PolicyVersionID, "approved", actor, "repeat")
			reject("23514", insert, a, p.PolicyVersionID, "draft", actor, "reset")
			reject("23514", "UPDATE company_policy_decisions SET reason = 'replacement'")
			reject("23514", "DELETE FROM company_policy_decisions")
			reject("23514", "TRUNCATE company_policy_decisions")
			rejectRestrictedDelete("policy_actor_fk", "DELETE FROM users WHERE id=$1", actor)
		}
		for _, change := range []string{
			"source_document = 'replacement'", "normalized_policy = '{}'",
			"ambiguities = '[]'", "content_sha256 = repeat('0',64)", "revision = 42",
			"source_url = NULL", "created_by = 'changed'", "company_id = company_id+1",
		} {
			reject("23514", "UPDATE company_policy_versions SET "+change+" WHERE id=$1", p.PolicyVersionID)
		}
		reject("23514", "DELETE FROM company_policy_versions WHERE id=$1", p.PolicyVersionID)
		reject("23514", "TRUNCATE company_policy_versions CASCADE")
		rejectRestrictedDelete("company_policy_versions_company_id_fkey", "DELETE FROM companies WHERE id=$1", a)
		got := getTestPolicy(t, s, a, p.PolicyVersionID)
		if got.Status != status || len(got.Decisions) != i || got.ContentSHA256 != p.ContentSHA256 {
			t.Fatalf("direct SQL changed %s version or audit", status)
		}
	}
	reject("23505", insert, a, p.PolicyVersionID, "revoked", actor, "repeat")
}

func TestCompanyPolicyIntegrity(t *testing.T) {
	d := policyTestDB(t, "pol_digest")
	s := d.Companies()
	company := policyTestCompany(t, d, "company")
	actor := policyTestActor(t, d, "operator")
	p := createTestPolicy(t, s, company, PolicyDraft{
		SourceType: "manual", SourceDocument: "a\nb", CreatedBy: "creator",
		NormalizedPolicy: json.RawMessage(`{"b":2,"a":1}`),
	})
	const canonical = `[null, "manual", null, "a\nb", {"a": 1, "b": 2}, []]`
	if p.ContentSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(canonical))) {
		t.Fatal("unexpected canonical policy digest")
	}

	// Simulate damaged storage only in this disposable database, with owner
	// privileges. Ordinary UPDATE is covered separately above.
	if _, err := d.Exec(`
		ALTER TABLE company_policy_versions DISABLE TRIGGER trg_policy_immutable;
		UPDATE company_policy_versions SET source_document='corrupt';
		ALTER TABLE company_policy_versions ENABLE TRIGGER trg_policy_immutable;`); err != nil {
		t.Fatal(err)
	}
	if v, err := s.GetPolicyVersion(company, p.PolicyVersionID); v != nil || !errors.Is(err, ErrPolicyIntegrity) {
		t.Fatal("read returned damaged policy")
	}
	if list, err := s.ListPolicyVersions(company); list != nil || !errors.Is(err, ErrPolicyIntegrity) {
		t.Fatal("list returned damaged policy")
	}
	if err := s.insertTestApproval(p.ProgramPolicyRef, actor, "reviewed"); !errors.Is(err, ErrPolicyIntegrity) {
		t.Fatal("approval did not detect damaged policy")
	}
}

func TestCompanyPolicyRedaction(t *testing.T) {
	dsn := scratchDSN(t, "pol_redact")
	observer, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("invalid test DSN")
	}
	q := u.Query()
	q.Set("default_query_exec_mode", "simple_protocol")
	u.RawQuery = q.Encode()
	pool, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	var pid int
	if err := pool.QueryRow("SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}
	checkStatement := func(table string) {
		t.Helper()
		var stmt string
		if err := observer.QueryRow("SELECT query FROM pg_stat_activity WHERE pid=$1", pid).Scan(&stmt); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stmt, "INSERT INTO "+table) || !strings.Contains(stmt, "$5") ||
			strings.Contains(stmt, "TEST-POLICY-DO-NOT-ECHO") {
			t.Fatal("policy write must use bound parameters even on a simple protocol connection")
		}
	}
	s := (&DB{DB: pool}).Companies()
	company := policyTestCompany(t, observer, "company")
	actor := policyTestActor(t, observer, "operator")
	v := createTestPolicy(t, s, company, policyTestDraft())
	checkStatement("public.company_policy_versions")
	if err := s.insertTestApproval(v.ProgramPolicyRef, actor, "TEST-POLICY-DO-NOT-ECHO"); err != nil {
		t.Fatal(err)
	}
	checkStatement("public.company_policy_decisions")

	// Reject bad JSON shape without PostgreSQL's native failing-row DETAIL.
	_, err = observer.Exec(`INSERT INTO company_policy_versions
		(company_id, source_type, source_document, normalized_policy, created_by)
		VALUES ($1, 'manual', $2, '[]', 'creator')`, company, policyTestDocument)
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "23514" || pg.Detail != "" ||
		strings.Contains(pg.Message, policyTestDocument) {
		t.Fatal("invalid draft error must not expose source content")
	}
}

func TestCompanyPolicyTemporaryShadow(t *testing.T) {
	dsn := scratchDSN(t, "pol_shadow")
	owner, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	company := policyTestCompany(t, owner, "real")
	actor := policyTestActor(t, owner, "operator")

	// Roles are cluster-wide, including for a disposable database.
	var pid int
	if err := owner.QueryRow("SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}
	role := fmt.Sprintf("wp09_dml_%d", pid)
	if _, err := owner.Exec("CREATE ROLE " + role + " NOLOGIN"); err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "42501" {
			t.Skip("requires CREATEROLE in a disposable cluster")
		}
		t.Fatal(err)
	}
	defer func() {
		if _, err := owner.Exec("DROP OWNED BY " + role + "; DROP ROLE " + role); err != nil {
			t.Error(err)
		}
	}()
	if _, err := owner.Exec(`
GRANT USAGE ON SCHEMA public TO ` + role + `;
GRANT SELECT, INSERT ON public.company_policy_versions, public.company_policy_decisions TO ` + role + `;
GRANT SELECT, UPDATE(id) ON public.companies, public.users TO ` + role + `;
GRANT USAGE ON SEQUENCE public.company_policy_versions_id_seq TO ` + role); err != nil {
		t.Fatal(err)
	}
	pool, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("SET ROLE " + role)
	s := (&DB{DB: pool}).Companies()
	p := createTestPolicy(t, s, company, policyTestDraft())
	exec("CREATE TEMP TABLE company_policy_decisions (LIKE public.company_policy_decisions)")
	exec(`INSERT INTO pg_temp.company_policy_decisions VALUES ($1,$2,'approved',$3,'fake',now())`, company, p.PolicyVersionID, actor)
	checkDraft := func() {
		t.Helper()
		got := getTestPolicy(t, s, company, p.PolicyVersionID)
		list, err := s.ListPolicyVersions(company)
		if err != nil || len(list) != 1 {
			t.Fatalf("list: count=%d err=%v", len(list), err)
		}
		var n int
		if err := owner.QueryRow("SELECT count(*) FROM public.company_policy_decisions").Scan(&n); err != nil {
			t.Fatal(err)
		}
		if got.Status != "draft" || list[0].Status != "draft" || len(got.Decisions)+len(list[0].Decisions)+n != 0 {
			t.Fatalf("Get=%s List=%s persistent decisions=%d", got.Status, list[0].Status, n)
		}
	}
	checkDraft()
	exec(`INSERT INTO pg_temp.company_policy_decisions VALUES ($1,$2,'revoked',$3,'fake',now())`, company, p.PolicyVersionID, actor)
	exec(`CREATE TEMP TABLE companies (LIKE public.companies);
CREATE TEMP TABLE users (LIKE public.users);
CREATE TEMP TABLE company_policy_versions (LIKE public.company_policy_versions);
CREATE FUNCTION pg_temp.company_policy_digest(public.company_policy_versions) RETURNS text
LANGUAGE sql AS $$ SELECT 'fake'::text $$;
SET search_path = pg_temp, pg_catalog`)
	checkDraft()
	t.Log("temporary_shadow_status=draft")
	t.Log("temporary_shadow_decisions=0")
	if err := s.insertTestApproval(p.ProgramPolicyRef, actor, "reviewed"); err != nil {
		t.Fatal(err)
	}
	approved := getTestPolicy(t, s, company, p.PolicyVersionID)
	if approved.Status != "approved" || len(approved.Decisions) != 1 || approved.Decisions[0].Reason != "reviewed" {
		t.Fatal("incorrect persistent approval")
	}
	if err := s.insertTestRevocation(approved.ProgramPolicyRef, actor, "retired"); err != nil {
		t.Fatal(err)
	}
	revoked := getTestPolicy(t, owner.Companies(), company, p.PolicyVersionID)
	if revoked.Status != "revoked" || len(revoked.Decisions) != 2 || revoked.Decisions[1].Reason != "retired" {
		t.Fatal("incorrect persistent revocation")
	}
	p2 := createTestPolicy(t, s, company, policyTestDraft())
	if p2.Revision != 2 || getTestPolicy(t, owner.Companies(), company, p2.PolicyVersionID).ContentSHA256 != p.ContentSHA256 {
		t.Fatal("create did not persist the real draft")
	}
	t.Log("persistent_tables_used=true")

	// An explicit ID must not reserve a future value of the shared allocator.
	var id int64
	if err := pool.QueryRow(`INSERT INTO public.company_policy_versions
		(id,company_id,source_type,source_document,normalized_policy,created_by)
		OVERRIDING SYSTEM VALUE VALUES (5000,$1,'manual','doc','{}','operator') RETURNING id`, company).Scan(&id); err != nil || id == 5000 {
		t.Fatalf("manual id not neutralized: id=%d err=%v", id, err)
	}
}

func TestCompanyPolicyListAndNumericScale(t *testing.T) {
	d := policyTestDB(t, "pol_numbers")
	s := d.Companies()
	company := policyTestCompany(t, d, "empty")
	if list, err := s.ListPolicyVersions(company); err != nil || len(list) != 0 {
		t.Fatal("existing company should have an empty history")
	}
	if list, err := s.ListPolicyVersions(company + 1); !errors.Is(err, ErrPolicyNotFound) || list != nil {
		t.Fatal("missing company must return ErrPolicyNotFound")
	}
	hash := func(num string) string {
		t.Helper()
		draft := policyTestDraft()
		draft.NormalizedPolicy = json.RawMessage(`{"n":` + num + `}`)
		return createTestPolicy(t, s, company, draft).ContentSHA256
	}
	one := hash("1")
	if one != hash("1e0") || one == hash("1.0") {
		t.Fatal("digest must preserve jsonb::text numeric scale")
	}
	for _, n := range []string{"1e131071", "1e-16383", "-0.01e131073"} {
		hash(n)
	}
	for _, n := range []string{"1e131072", "1e-16384", "10e131071", "-0.01e131074", "1e999999999999999999999999"} {
		if validPolicyJSON([]byte(`{"n":`+n+`}`), '{') {
			t.Errorf("accepted out-of-range number %s", n)
		}
	}
}
