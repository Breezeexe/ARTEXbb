package db

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

var (
	ErrPolicyNotFound  = errors.New("policy version not found")
	ErrPolicyConflict  = errors.New("policy transition conflicts with expected state")
	ErrPolicyIntegrity = errors.New("policy content digest mismatch")
	ErrPolicyInvalid   = errors.New("invalid policy input")
	// Never wrap driver errors: PostgreSQL details can include the failing row.
	errPolicyStorage = errors.New("policy storage operation failed")
)

// Keep the WP-09 validation messages while giving API callers a typed
// category that does not require checking strings or rendering stored data.
type policyValidationError string

func (e policyValidationError) Error() string     { return string(e) }
func (e policyValidationError) Is(err error) bool { return err == ErrPolicyInvalid }

// PolicyText rejects malformed escapes before encoding/json can silently
// replace a lone UTF-16 surrogate in the original document with U+FFFD.
type PolicyText string

func (s *PolicyText) UnmarshalJSON(raw []byte) error {
	if !validPolicyJSON(raw, '"') {
		return ErrPolicyInvalid
	}
	return json.Unmarshal(raw, (*string)(s))
}

// PolicyDraft contains no lifecycle fields. SourceURL is inert provenance.
// NormalizedPolicy is a JSON object; Ambiguities is an optional JSON array.
type PolicyDraft struct {
	VersionLabel     string
	SourceType       string
	SourceURL        string
	SourceDocument   string
	NormalizedPolicy json.RawMessage
	Ambiguities      json.RawMessage
	CreatedBy        string
}

type PolicyDecision struct {
	Status    string    `json:"status"`
	ActorID   int64     `json:"actor_id"`
	Reason    string    `json:"reason"`
	DecidedAt time.Time `json:"decided_at"`
}

// PolicyVersion includes the history and its status in one database snapshot.
// ContentSHA256 is defined by public.company_policy_digest in migration 0051.
type PolicyVersion struct {
	ProgramPolicyRef
	PolicyDraft
	Revision      int64
	CreatedAt     time.Time
	ContentSHA256 string
	Decisions     []PolicyDecision
}

// PolicyStore runs the existing policy operations on a single query executor.
// WithPolicyOperator binds it to the transaction holding the authorization
// locks. The unguarded CompanyStore methods keep the WP-09 storage contract.
type PolicyStore struct {
	query policyQueryer
	ctx   context.Context
}

type policyQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func (s *CompanyStore) policyStore() *PolicyStore {
	return &PolicyStore{query: s.db, ctx: context.Background()}
}

func (s *CompanyStore) CreatePolicyDraft(companyID int64, draft PolicyDraft) (*PolicyVersion, error) {
	return s.policyStore().CreatePolicyDraft(companyID, draft)
}

func (s *CompanyStore) GetPolicyVersion(companyID, id int64) (*PolicyVersion, error) {
	return s.policyStore().GetPolicyVersion(companyID, id)
}

func (s *CompanyStore) ListPolicyVersions(companyID int64) ([]PolicyVersion, error) {
	return s.policyStore().ListPolicyVersions(companyID)
}

func (s *CompanyStore) ApprovePolicyVersion(expected ProgramPolicyRef, actorID int64, reason string) error {
	return s.policyStore().ApprovePolicyVersion(expected, actorID, reason)
}

func (s *CompanyStore) RevokePolicyVersion(expected ProgramPolicyRef, actorID int64, reason string) error {
	return s.policyStore().RevokePolicyVersion(expected, actorID, reason)
}

// LockCompany verifies the owner exists and prevents deletion until the policy
// insert. It is only useful on the transaction-bound store.
func (s *PolicyStore) LockCompany(companyID int64) error {
	var exists int
	err := s.query.QueryRowContext(s.ctx,
		`SELECT 1 FROM public.companies WHERE id OPERATOR(pg_catalog.=) $1 FOR KEY SHARE`, companyID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrPolicyNotFound
	}
	if err != nil {
		return errPolicyStorage
	}
	return nil
}

// CreateProgramDraft runs inside WithPolicyOperator. The identity and first
// revision must commit together; a name conflict never reuses an existing owner.
func (s *PolicyStore) CreateProgramDraft(name, source string, normalized json.RawMessage, actorID int64) (*PolicyVersion, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 255 || strings.TrimSpace(source) == "" ||
		!validPolicyText(name, source) || actorID <= 0 {
		return nil, ErrPolicyInvalid
	}
	var id int64
	err := s.query.QueryRowContext(s.ctx, `
INSERT INTO public.companies(name, nkey) VALUES ($1, $2)
ON CONFLICT (nkey) DO NOTHING RETURNING id`,
		pgx.QueryExecModeDescribeExec, name, companyNKey(name)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrCompanyNameConflict
	}
	if err != nil {
		return nil, errPolicyStorage
	}
	draft := PolicyDraft{
		SourceType: "manual", SourceDocument: source,
		NormalizedPolicy: json.RawMessage("{}"), CreatedBy: "user:" + strconv.FormatInt(actorID, 10),
	}
	if normalized != nil {
		// A new program has no ID at review time. Bind only an unowned
		// suggestion, inside the transaction that allocated its owner.
		if !validPolicyJSON(normalized, '{') {
			return nil, ErrPolicyInvalid
		}
		review, err := readRuleReview(normalized)
		if err != nil || review == nil {
			return nil, ErrPolicyInvalid
		}
		if review.CompanyID != 0 || review.BaseID != 0 {
			return nil, ErrPolicyConflict
		}
		review.CompanyID = id
		draft.NormalizedPolicy, err = json.Marshal(map[string]any{"rules_review": review})
		if err != nil {
			return nil, ErrPolicyInvalid
		}
		draft.SourceType = "agent"
	}
	return s.CreatePolicyDraft(id, draft)
}

// Resolve both the relations and equality operators independently of the
// caller's search_path. No session settings are changed on pooled connections.
const policyColumns = `v.company_id, v.id, v.revision, COALESCE(v.version_label, ''),
	v.source_type, COALESCE(v.source_url, ''), v.source_document, v.normalized_policy,
	v.ambiguities, v.created_by, v.created_at, v.content_sha256,
	v.content_sha256 OPERATOR(pg_catalog.=) public.company_policy_digest(v)`

func scanPolicyVersion(row interface{ Scan(...any) error }) (*PolicyVersion, error) {
	var v PolicyVersion
	var intact bool
	var history []byte
	err := row.Scan(&v.CompanyID, &v.PolicyVersionID, &v.Revision, &v.VersionLabel,
		&v.SourceType, &v.SourceURL, &v.SourceDocument, &v.NormalizedPolicy,
		&v.Ambiguities, &v.CreatedBy, &v.CreatedAt, &v.ContentSHA256, &intact, &history)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPolicyNotFound
	}
	if err != nil {
		return nil, errPolicyStorage
	}
	if !intact || json.Unmarshal(history, &v.Decisions) != nil {
		return nil, ErrPolicyIntegrity
	}
	v.Version, v.Status = ProgramContractVersion, ProgramPolicyDraft
	for _, decision := range v.Decisions {
		if !v.CanTransitionTo(decision.Status) {
			return nil, ErrPolicyIntegrity
		}
		v.Status = decision.Status
	}
	return &v, nil
}

// CreatePolicyDraft always appends; the database assigns revision, time and digest.
func (s *PolicyStore) CreatePolicyDraft(companyID int64, draft PolicyDraft) (*PolicyVersion, error) {
	if draft.Ambiguities == nil {
		draft.Ambiguities = json.RawMessage("[]")
	}
	if companyID <= 0 || strings.TrimSpace(draft.CreatedBy) == "" ||
		strings.TrimSpace(draft.SourceType) == "" || draft.SourceDocument == "" ||
		!validPolicyText(draft.VersionLabel, draft.SourceType, draft.SourceURL, draft.SourceDocument, draft.CreatedBy) ||
		!validPolicyJSON(draft.NormalizedPolicy, '{') || !validPolicyJSON(draft.Ambiguities, '[') {
		return nil, policyValidationError("invalid policy draft")
	}
	review, err := prepareRuleReview(companyID, &draft)
	if err != nil {
		return nil, err
	}
	if review == nil {
		return s.insertPolicyDraft(companyID, draft)
	}
	var saved *PolicyVersion
	err = s.writeAtPolicyHead(companyID, review.BaseID, func(store *PolicyStore) error {
		var err error
		saved, err = store.insertPolicyDraft(companyID, draft)
		return err
	})
	if err != nil {
		return nil, err
	}
	return saved, nil
}

func (s *PolicyStore) insertPolicyDraft(companyID int64, draft PolicyDraft) (*PolicyVersion, error) {
	// Force extended protocol even on simple_protocol connections: policy
	// data must stay in bind parameters, never in the SQL statement text.
	return scanPolicyVersion(s.query.QueryRowContext(s.ctx, `
INSERT INTO public.company_policy_versions AS v
    (company_id, version_label, source_type, source_url, source_document,
     normalized_policy, ambiguities, created_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
RETURNING `+policyColumns+`, '[]'::pg_catalog.jsonb`,
		pgx.QueryExecModeDescribeExec, companyID, nullIfEmpty(draft.VersionLabel), draft.SourceType,
		nullIfEmpty(draft.SourceURL), draft.SourceDocument, draft.NormalizedPolicy, draft.Ambiguities, draft.CreatedBy))
}

// Order by lifecycle step, not wall-clock time (which may tie or move backwards).
const selectPolicyVersions = `SELECT ` + policyColumns + `,
    COALESCE((SELECT pg_catalog.jsonb_agg(d ORDER BY (d.status OPERATOR(pg_catalog.=) 'revoked'))
              FROM public.company_policy_decisions d
              WHERE d.company_id OPERATOR(pg_catalog.=) v.company_id
                AND d.policy_version_id OPERATOR(pg_catalog.=) v.id), '[]'::pg_catalog.jsonb)
FROM public.company_policy_versions v WHERE v.company_id OPERATOR(pg_catalog.=) $1`

func (s *PolicyStore) GetPolicyVersion(companyID, id int64) (*PolicyVersion, error) {
	return scanPolicyVersion(s.query.QueryRowContext(s.ctx, selectPolicyVersions+" AND v.id OPERATOR(pg_catalog.=) $2", companyID, id))
}

// ListPolicyVersions returns the company's revisions newest first.
func (s *PolicyStore) ListPolicyVersions(companyID int64) ([]PolicyVersion, error) {
	rows, err := s.query.QueryContext(s.ctx, selectPolicyVersions+" ORDER BY v.revision DESC", companyID)
	if err != nil {
		return nil, errPolicyStorage
	}
	defer rows.Close()
	var out []PolicyVersion
	for rows.Next() {
		v, err := scanPolicyVersion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *v)
	}
	if rows.Err() != nil {
		return nil, errPolicyStorage
	}
	// An existing company can legitimately have no policies.
	if len(out) == 0 {
		var exists bool
		if err := s.query.QueryRowContext(s.ctx, "SELECT EXISTS (SELECT 1 FROM public.companies WHERE id OPERATOR(pg_catalog.=) $1)", companyID).Scan(&exists); err != nil {
			return nil, errPolicyStorage
		}
		if !exists {
			return nil, ErrPolicyNotFound
		}
	}
	return out, nil
}

// ApprovePolicyVersion and RevokePolicyVersion require an explicit operator
// decision. The caller must pass the authenticated, authorized user's ID,
// never a value derived from policy text or model output. Storage verifies
// an active account, not the caller's permissions. The reference identifies
// one immutable revision; stale states and repeats return ErrPolicyConflict.
func (s *PolicyStore) ApprovePolicyVersion(expected ProgramPolicyRef, actorID int64, reason string) error {
	return s.decidePolicy(expected, ProgramPolicyApproved, actorID, reason)
}

func (s *PolicyStore) RevokePolicyVersion(expected ProgramPolicyRef, actorID int64, reason string) error {
	return s.decidePolicy(expected, ProgramPolicyRevoked, actorID, reason)
}

func (s *PolicyStore) decidePolicy(expected ProgramPolicyRef, next string, actorID int64, reason string) error {
	if actorID <= 0 || !validPolicyText(reason) || strings.TrimSpace(reason) == "" {
		return policyValidationError("policy decision requires an operator and reason")
	}
	if !expected.CanTransitionTo(next) {
		return ErrPolicyConflict
	}
	write := func(store *PolicyStore) error {
		return store.insertPolicyDecision(expected, next, actorID, reason)
	}
	if next != ProgramPolicyApproved {
		return write(s)
	}
	// Content is immutable; only the head comparison must be held through
	// the decision insert, which also verifies integrity and prior status.
	v, err := s.GetPolicyVersion(expected.CompanyID, expected.PolicyVersionID)
	if err != nil {
		return err
	}
	review, err := v.reviewForApproval()
	if err != nil {
		return err
	}
	if review == nil {
		return write(s)
	}
	if !review.Matches(v.CompanyID, v.SourceDocument) || !review.ValidItems(v.SourceDocument) || len(review.Issues()) != 0 {
		return ErrPolicyConflict
	}
	return s.writeAtPolicyHead(v.CompanyID, v.PolicyVersionID, write)
}

func (s *PolicyStore) insertPolicyDecision(expected ProgramPolicyRef, next string, actorID int64, reason string) error {
	// The decision PK is the compare-and-set: approval can only win once,
	// even after revocation. A revoke also needs a visible prior approval.
	// Keep the tenant check and the write in the same statement.
	var intact, inserted bool
	err := s.query.QueryRowContext(s.ctx, `
WITH target AS (
    SELECT company_id, id, content_sha256 OPERATOR(pg_catalog.=) public.company_policy_digest(v) AS intact
    FROM public.company_policy_versions v
    WHERE company_id OPERATOR(pg_catalog.=) $1 AND id OPERATOR(pg_catalog.=) $2
), decision AS (
    INSERT INTO public.company_policy_decisions(company_id, policy_version_id, status, actor_id, reason)
    SELECT company_id, id, $3, $4, $5 FROM target
    WHERE intact AND NOT EXISTS (
        SELECT 1 FROM public.company_policy_decisions
        WHERE company_id OPERATOR(pg_catalog.=) $1
          AND policy_version_id OPERATOR(pg_catalog.=) $2
          AND status OPERATOR(pg_catalog.=) $3
    ) AND ($3 OPERATOR(pg_catalog.=) 'approved' OR EXISTS (
        SELECT 1 FROM public.company_policy_decisions
        WHERE company_id OPERATOR(pg_catalog.=) $1
          AND policy_version_id OPERATOR(pg_catalog.=) $2
          AND status OPERATOR(pg_catalog.=) 'approved'
    ))
    ON CONFLICT DO NOTHING RETURNING 1
)
SELECT intact, EXISTS (SELECT 1 FROM decision) FROM target`,
		pgx.QueryExecModeDescribeExec, expected.CompanyID, expected.PolicyVersionID, next, actorID, reason).Scan(&intact, &inserted)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ErrPolicyNotFound
	case err != nil:
		return errPolicyStorage
	case !intact:
		return ErrPolicyIntegrity
	case !inserted:
		return ErrPolicyConflict
	default:
		return nil
	}
}

func validPolicyText(fields ...string) bool {
	for _, s := range fields {
		if !utf8.ValidString(s) || strings.IndexByte(s, 0) >= 0 {
			return false
		}
	}
	return true
}

// PostgreSQL can include JSON input in error CONTEXT while binding, before
// any trigger runs. Check original tokens, including keys and duplicate values:
// unmarshalling would replace lone surrogates and could round large numbers.
func validPolicyJSON(raw []byte, root byte) bool {
	if !utf8.Valid(raw) || !json.Valid(raw) || bytes.TrimSpace(raw)[0] != root {
		return false
	}
	// json.Valid guarantees complete strings, escapes and number delimiters.
	inString := false
	for i := 0; i < len(raw); i++ {
		switch b := raw[i]; {
		case b == '"':
			inString = !inString
		case b == '\\':
			i++
			if raw[i] != 'u' {
				continue
			}
			unit, _ := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
			i += 4
			switch {
			case unit == 0 || (unit >= 0xdc00 && unit <= 0xdfff):
				return false
			case unit >= 0xd800 && unit <= 0xdbff:
				if !bytes.HasPrefix(raw[i+1:], []byte(`\u`)) {
					return false
				}
				low, _ := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
				if low < 0xdc00 || low > 0xdfff {
					return false
				}
				i += 6
			}
		case !inString && b >= '0' && b <= '9':
			// A leading minus doesn't affect precision or scale.
			n := bytes.IndexAny(raw[i:], ",]} \t\r\n")
			if n < 0 || !validPolicyNumber(string(raw[i:i+n])) {
				return false
			}
			i += n - 1
		}
	}
	return true
}

// JSONB uses PostgreSQL numeric: at most 131072 integral digits and
// 16383 places after the point. Keep scale, including trailing zeros.
func validPolicyNumber(s string) bool {
	var exp int64
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		var err error
		exp, err = strconv.ParseInt(s[i+1:], 10, 32)
		if err != nil {
			return false
		}
		s = s[:i]
	}
	whole, frac, _ := strings.Cut(s, ".")
	if int64(len(frac))-exp > 16383 {
		return false
	}
	digits := len(whole)
	if whole == "0" {
		digits = len(strings.TrimLeft(frac, "0")) - len(frac)
	}
	return int64(digits)+exp <= 131072
}
