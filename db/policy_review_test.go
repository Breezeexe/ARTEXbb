package db

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Autumn-27/artex/internal/rulereview"
)

func TestCompanyPolicyReviewDecision(t *testing.T) {
	d := policyTestDB(t, "review")
	s := d.Companies()
	company := policyTestCompany(t, d, "A")
	actor, err := d.GetUserByUsername("ARTEX")
	if err != nil || actor == nil {
		t.Fatalf("seeded operator: %v", err)
	}
	const sid = "review-session"
	if _, err := d.CreateSession(sid, actor.ID, time.Now().Add(time.Hour), "", ""); err != nil {
		t.Fatal(err)
	}
	approve := func(ref ProgramPolicyRef) error {
		return d.WithPolicyOperator(t.Context(), actor.ID, sid, func(store *PolicyStore) error {
			return store.ApprovePolicyVersion(ref, "reviewed")
		})
	}
	input := policyTestDraft()
	input.SourceDocument = "Scope: Edition\nExcluded: edition"
	suggestion, _ := rulereview.Propose(company, 0, input.SourceDocument)
	// A suggestion that quotes complete source lines, including their
	// labels, must have the same conflicts as a locally parsed one.
	suggestion.Review.Items[0].Text = "Scope: Edition"
	suggestion.Review.Items[1].Text = "Excluded: edition"
	input.NormalizedPolicy, _ = json.Marshal(map[string]any{"rules_review": suggestion.Review})
	row := createTestPolicy(t, s, company, input)
	if err := approve(row.ProgramPolicyRef); !errors.Is(err, ErrPolicyConflict) {
		t.Fatalf("approval despite conflict: %v", err)
	}
	if got := getTestPolicy(t, s, company, row.PolicyVersionID); got.Status != "draft" || len(got.Decisions) != 0 {
		t.Fatal("conflict recorded a decision")
	}
	suggestion.Review.BaseID = row.PolicyVersionID
	suggestion.Review.Items[1].Rejected = true
	input.NormalizedPolicy, _ = json.Marshal(map[string]any{"rules_review": suggestion.Review})
	older := createTestPolicy(t, s, company, input)
	createTestPolicy(t, s, company, policyTestDraft())
	if err := approve(older.ProgramPolicyRef); !errors.Is(err, ErrPolicyConflict) {
		t.Fatalf("stale approval: %v", err)
	}
}
