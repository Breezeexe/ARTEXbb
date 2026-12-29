package db

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Autumn-27/artex/internal/rulereview"
)

func TestSingleOperatorPopulation(t *testing.T) {
	d := policyTestDB(t, "sole_operator")
	artex, err := d.GetUserByUsername("ARTEX")
	if err != nil || artex == nil {
		t.Fatalf("seeded operator: %v", err)
	}
	check := func(id int64, want bool) {
		t.Helper()
		if got, err := d.IsSoleActiveUser(id); err != nil || got != want {
			t.Fatalf("IsSoleActiveUser(%d)=%v, %v; want %v", id, got, err, want)
		}
	}
	check(artex.ID, true)
	check(artex.ID+1, false)
	check(-1, false)
	extra := policyTestActor(t, d, "second")
	third := policyTestActor(t, d, "third")
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := d.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE public.users SET disabled_at=now() WHERE id=$1", third)
	check(artex.ID, false)
	check(extra, false)
	exec("UPDATE public.users SET disabled_at=now() WHERE id=$1", extra)
	check(artex.ID, true)
	check(extra, false)
	check(third, false)
	exec("UPDATE public.users SET disabled_at=now()")
	check(artex.ID, false)
	check(extra, false)
	exec("UPDATE public.users SET disabled_at=NULL WHERE id=$1", third)
	check(artex.ID, false)
	check(third, true) // Neither the username ARTEX nor break-glass is required.
	check(third+100, false)

	// A temporary users table with a different enabled user must not affect
	// the result, even if it is first on search_path.
	d.SetMaxOpenConns(1)
	exec("CREATE TEMP TABLE users(id bigint, disabled_at timestamptz)")
	exec("INSERT INTO pg_temp.users VALUES ($1, NULL)", artex.ID)
	exec("SET search_path=pg_temp,pg_catalog")
	check(third, true)
	check(artex.ID, false)

	// Make the qualified lookup fail, while the temp shadow still exists.
	exec("ALTER TABLE public.users RENAME TO sole_users_unavailable")
	if got, err := d.IsSoleActiveUser(artex.ID); err == nil || got {
		t.Fatalf("failed DB lookup = %v, %v; want false and an error", got, err)
	}
}

func TestSingleOperatorTransactionRollback(t *testing.T) {
	d := policyTestDB(t, "sole_tx")
	artex, err := d.GetUserByUsername("ARTEX")
	if err != nil || artex == nil {
		t.Fatalf("seeded operator: %v", err)
	}
	ctx := context.Background()
	const sid = "single-operator-test-session"
	if _, err := d.CreateSession(sid, artex.ID, time.Now().Add(time.Hour), "", ""); err != nil {
		t.Fatal(err)
	}
	company := policyTestCompany(t, d, "guarded program")
	input := policyTestDraft()
	input.SourceDocument = "Scope: Catalog"
	proposal, _ := rulereview.Propose(company, 0, input.SourceDocument)
	input.NormalizedPolicy, _ = json.Marshal(map[string]any{"rules_review": proposal.Review})
	version := createTestPolicy(t, d.Companies(), company, input)

	rollback := errors.New("test abort")
	err = d.WithPolicyOperator(ctx, artex.ID, sid, func(store *PolicyStore) error {
		if err := store.ApprovePolicyVersion(version.ProgramPolicyRef, "test"); err != nil {
			return err
		}
		v, err := store.GetPolicyVersion(company, version.PolicyVersionID)
		if err != nil {
			return err
		}
		if v.Status != ProgramPolicyApproved {
			t.Error("transaction could not read its own decision")
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("transaction returned %v", err)
	}
	if v := getTestPolicy(t, d.Companies(), company, version.PolicyVersionID); v.Status != ProgramPolicyDraft || len(v.Decisions) != 0 {
		t.Fatal("rolled-back decision escaped the authorization transaction")
	}
}
