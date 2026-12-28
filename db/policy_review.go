package db

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/Autumn-27/artex/internal/rulereview"
)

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

func (s *PolicyStore) prepareRuleReview(companyID int64, draft *PolicyDraft) error {
	review, err := readRuleReview(draft.NormalizedPolicy)
	if err != nil || review == nil {
		return err
	}
	if !review.Matches(companyID, draft.SourceDocument) {
		return ErrPolicyConflict
	}
	if !review.ValidItems(draft.SourceDocument) {
		return ErrPolicyInvalid
	}
	head, err := s.LockPolicyHead(companyID)
	if err != nil {
		return err
	}
	if head != review.BaseID {
		return ErrPolicyConflict
	}
	// Keep the exact, validated representation used for the decision, even
	// when the input contained duplicate JSON keys or omitted defaults.
	draft.NormalizedPolicy, err = json.Marshal(map[string]any{"rules_review": review})
	if err != nil {
		return ErrPolicyInvalid
	}
	draft.Ambiguities, err = json.Marshal(review.Issues())
	if err != nil {
		return ErrPolicyInvalid
	}
	return nil
}

// CheckRuleApproval runs in the operator transaction, immediately before
// recording approval. An older draft remains readable but is no longer current.
func (s *PolicyStore) CheckRuleApproval(v *PolicyVersion) error {
	review, err := readRuleReview(v.NormalizedPolicy)
	if err != nil || review == nil {
		return err
	}
	if !review.Matches(v.CompanyID, v.SourceDocument) || !review.ValidItems(v.SourceDocument) || len(review.Issues()) != 0 {
		return ErrPolicyConflict
	}
	head, err := s.LockPolicyHead(v.CompanyID)
	if err != nil {
		return err
	}
	if head != v.PolicyVersionID {
		return ErrPolicyConflict
	}
	return nil
}
