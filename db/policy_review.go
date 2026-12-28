package db

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/Autumn-27/artex/internal/rulereview"
)

// Only structured proposals depend on the head. WithPolicyOperator already
// holds a transaction; direct CompanyStore writes need one for the lock.
func (s *PolicyStore) writeAtPolicyHead(companyID, expectedID int64, write func(*PolicyStore) error) error {
	checked := func(store *PolicyStore) error {
		id, err := store.LockPolicyHead(companyID)
		if err != nil {
			return err
		}
		if id != expectedID {
			return ErrPolicyConflict
		}
		return write(store)
	}
	d, unbound := s.query.(*DB)
	if !unbound {
		return checked(s)
	}
	tx, err := d.BeginTx(s.ctx, nil)
	if err != nil {
		return errPolicyStorage
	}
	defer tx.Rollback() //nolint:errcheck
	if err := checked(&PolicyStore{ctx: s.ctx, query: tx}); err != nil {
		return err
	}
	if tx.Commit() != nil {
		return errPolicyStorage
	}
	return nil
}

// LockPolicyHead serializes the read with the revision allocator (0051).
// At READ COMMITTED the second statement sees inserts committed during the
// lock wait. A program with no revisions has head 0.
func (s *PolicyStore) LockPolicyHead(companyID int64) (int64, error) {
	var id int64
	err := s.query.QueryRowContext(s.ctx,
		`SELECT id FROM public.companies WHERE id OPERATOR(pg_catalog.=) $1 FOR NO KEY UPDATE`, companyID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrPolicyNotFound
	}
	if err != nil {
		return 0, errPolicyStorage
	}
	err = s.query.QueryRowContext(s.ctx, `SELECT id FROM public.company_policy_versions
		WHERE company_id OPERATOR(pg_catalog.=) $1 ORDER BY revision DESC LIMIT 1`, companyID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, errPolicyStorage
	}
	return id, nil
}

// Older policies store opaque JSON. A structured review is the sole member
// of its normalized object, so it cannot hide additional policy fields.
func readRuleReview(raw json.RawMessage) (*rulereview.Review, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil, ErrPolicyInvalid
	}
	data, ok := fields["rules_review"]
	if !ok {
		return nil, nil
	}
	var review rulereview.Review
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if len(fields) != 1 || dec.Decode(&review) != nil {
		return nil, ErrPolicyInvalid
	}
	return &review, nil
}

func prepareRuleReview(companyID int64, draft *PolicyDraft) (*rulereview.Review, error) {
	review, err := readRuleReview(draft.NormalizedPolicy)
	if err != nil || review == nil {
		return nil, err
	}
	if !review.Matches(companyID, draft.SourceDocument) {
		return nil, ErrPolicyConflict
	}
	if !review.ValidItems(draft.SourceDocument) {
		return nil, ErrPolicyInvalid
	}
	// Keep the exact, validated representation used for the decision, even
	// when the input contained duplicate JSON keys or omitted defaults.
	draft.NormalizedPolicy, err = json.Marshal(map[string]any{"rules_review": review})
	if err != nil {
		return nil, ErrPolicyInvalid
	}
	draft.Ambiguities, err = json.Marshal(review.Issues())
	if err != nil {
		return nil, ErrPolicyInvalid
	}
	return review, nil
}

// RequiresRuleReview identifies a draft that still needs to be parsed.
func (v *PolicyVersion) RequiresRuleReview() bool {
	if v.Status != ProgramPolicyDraft {
		return false
	}
	_, err := v.reviewForApproval()
	return err != nil
}

// Keep text-only imports distinct from legacy policies. An opaque JSON
// field cannot override contradictory source clauses.
func (v *PolicyVersion) reviewForApproval() (*rulereview.Review, error) {
	if bytes.Equal(v.NormalizedPolicy, []byte("{}")) {
		return nil, ErrPolicyConflict
	}
	review, err := readRuleReview(v.NormalizedPolicy)
	if err != nil || review != nil {
		return review, err
	}
	parsed, ok := rulereview.Propose(v.CompanyID, 0, v.SourceDocument)
	if !ok {
		return nil, ErrPolicyConflict
	}
	for _, issue := range parsed.Issues {
		if issue.Code == "conflict" {
			return nil, ErrPolicyConflict
		}
	}
	return nil, nil
}
