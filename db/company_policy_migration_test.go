package db

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestCompanyPolicyMigrationFresh(t *testing.T) {
	dsn := scratchDSN(t, "policy_fresh")
	d, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	assertEmbeddedApplied(t, d)
	assertCompanyPolicyTablesEmpty(t, d)
}

func TestCompanyPolicyMigrationUpgrade(t *testing.T) {
	for _, viaOpen := range []bool{false, true} {
		name := "standalone_0051"
		if viaOpen {
			name = "db_open"
		}
		t.Run(name, func(t *testing.T) {
			dsn := scratchDSN(t, "policy_"+name)
			ctx := context.Background()
			raw, err := sql.Open("pgx", dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			if err := ensureDatabase(dsn); err != nil {
				t.Fatal(err)
			}

			legacySchema, _, ok := strings.Cut(schemaSQL, "-- WP-09: company policy versions")
			if !ok {
				t.Fatal("missing WP-09 schema boundary")
			}
			ms, err := loadMigrations(migrationsFS())
			if err != nil {
				t.Fatal(err)
			}
			through50, through51 := fstest.MapFS{}, fstest.MapFS{}
			for _, m := range ms {
				if m.version < 51 {
					through50[m.name] = &fstest.MapFile{Data: []byte(m.sql)}
				}
				if m.version <= 51 {
					through51[m.name] = &fstest.MapFile{Data: []byte(m.sql)}
				}
			}
			if err := withSchemaMigrationLock(ctx, raw, func(conn *sql.Conn) error {
				if _, err := conn.ExecContext(ctx, legacySchema); err != nil {
					return err
				}
				return applyMigrations(ctx, conn, through50)
			}); err != nil {
				t.Fatal(err)
			}
			before := readApplied(t, &DB{DB: raw})
			if len(before) != 50 || before[len(before)-1].name != "0050_remove_turbo.sql" {
				t.Fatalf("legacy migration ledger has %d rows; expected migration 0050", len(before))
			}
			var noPolicyTables bool
			if err := raw.QueryRow(`SELECT to_regclass('company_policy_versions') IS NULL
				AND to_regclass('company_policy_decisions') IS NULL`).Scan(&noPolicyTables); err != nil || !noPolicyTables {
				t.Fatalf("legacy policy tables absent=%v, error=%v", noPolicyTables, err)
			}
			var companyID, actorID int64
			if err := raw.QueryRow(`INSERT INTO companies(name, nkey) VALUES ('Existing Program', 'existing program') RETURNING id`).Scan(&companyID); err != nil {
				t.Fatal(err)
			}
			if err := raw.QueryRow(`INSERT INTO users(username) VALUES ('existing-operator') RETURNING id`).Scan(&actorID); err != nil {
				t.Fatal(err)
			}

			d := &DB{DB: raw}
			if viaOpen {
				d, err = Open(dsn)
				if err != nil {
					t.Fatal(err)
				}
				defer d.Close()
			} else if err := withSchemaMigrationLock(ctx, raw, func(conn *sql.Conn) error {
				return applyMigrations(ctx, conn, through51)
			}); err != nil {
				t.Fatal(err)
			}
			after := readApplied(t, d)
			if len(after) < len(before)+1 || after[50].name != "0051_company_policy_versions.sql" ||
				!slices.Equal(after[:50], before) {
				t.Fatal("0051 did not append to the unchanged 0050 migration ledger")
			}
			assertCompanyPolicyTablesEmpty(t, d)
			policyID, times := seedCompanyPolicyMigrationAudit(t, d, companyID, actorID)

			reopened, err := Open(dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			applied := assertEmbeddedApplied(t, reopened)
			if len(applied) < len(after) || !slices.Equal(applied[:len(after)], after) {
				t.Fatal("Open changed previously applied migrations")
			}
			assertCompanyPolicyMigrationAudit(t, reopened, companyID, policyID, actorID, times)
		})
	}
}

func assertCompanyPolicyTablesEmpty(t *testing.T, d *DB) {
	t.Helper()
	var empty bool
	if err := d.QueryRow(`SELECT NOT EXISTS(SELECT 1 FROM company_policy_versions)
		AND NOT EXISTS(SELECT 1 FROM company_policy_decisions)`).Scan(&empty); err != nil || !empty {
		t.Fatalf("expected empty policy tables, empty=%v, error=%v", empty, err)
	}
}

func seedCompanyPolicyMigrationAudit(t *testing.T, d *DB, companyID, actorID int64) (int64, [2]time.Time) {
	t.Helper()
	var policyID, revision int64
	if err := d.QueryRow(`INSERT INTO company_policy_versions
		(company_id, source_type, source_document, normalized_policy, created_by)
		VALUES ($1, 'manual', 'legacy upgrade fixture', '{}', 'existing-operator')
		RETURNING id, revision`, companyID).Scan(&policyID, &revision); err != nil || revision != 1 {
		t.Fatalf("first policy revision=%d, error=%v", revision, err)
	}
	var times [2]time.Time
	for i, status := range []string{"approved", "revoked"} {
		if err := d.QueryRow(`INSERT INTO company_policy_decisions
			(company_id, policy_version_id, status, actor_id, reason)
			VALUES ($1, $2, $3, $4, 'migration fixture: ' || $3) RETURNING decided_at`,
			companyID, policyID, status, actorID).Scan(&times[i]); err != nil {
			t.Fatalf("insert %s: %v", status, err)
		}
	}
	return policyID, times
}

func assertCompanyPolicyMigrationAudit(t *testing.T, d *DB, companyID, policyID, actorID int64, times [2]time.Time) {
	t.Helper()
	var retained bool
	if err := d.QueryRow(`SELECT EXISTS (
		SELECT 1 FROM company_policy_versions p JOIN companies c ON c.id=p.company_id
		WHERE p.id=$1 AND c.id=$2 AND c.name='Existing Program' AND p.revision=1
		  AND p.source_document='legacy upgrade fixture' AND p.created_by='existing-operator'
	)`, policyID, companyID).Scan(&retained); err != nil || !retained {
		t.Fatalf("policy and owner retained=%v, error=%v", retained, err)
	}
	var count int
	if err := d.QueryRow(`SELECT count(*) FROM company_policy_decisions
		WHERE company_id=$1 AND policy_version_id=$2`, companyID, policyID).Scan(&count); err != nil || count != 2 {
		t.Fatalf("decision count=%d, error=%v", count, err)
	}
	for i, status := range []string{"approved", "revoked"} {
		var gotActor int64
		var reason string
		var decidedAt time.Time
		if err := d.QueryRow(`SELECT actor_id, reason, decided_at FROM company_policy_decisions
			WHERE company_id=$1 AND policy_version_id=$2 AND status=$3`, companyID, policyID, status).
			Scan(&gotActor, &reason, &decidedAt); err != nil {
			t.Fatal(err)
		}
		if gotActor != actorID || reason != "migration fixture: "+status || !decidedAt.Equal(times[i]) {
			t.Errorf("%s audit changed after reopen", status)
		}
	}
}
