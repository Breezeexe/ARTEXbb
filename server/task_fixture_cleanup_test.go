package server

import (
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/jackc/pgx/v5"
)

func openTaskFixtureDB(t *testing.T) *db.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ARTEX_PG_DSN"))
	if dsn == "" {
		db.SkipNoPG(t)
	}
	pg, err := db.Open(dsn)
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = pg.Close() })
	return pg
}

func deleteTaskOnCleanup(t *testing.T, pg *db.DB, id int64) {
	t.Helper()
	t.Cleanup(func() {
		if err := pg.DeleteTask(id); err != nil {
			t.Errorf("delete fixture task %d: %v", id, err)
		}
	})
}

func deleteCompanyOnCleanup(t *testing.T, pg *db.DB, id int64) {
	t.Helper()
	t.Cleanup(func() {
		if err := pg.Companies().DeleteCompany(id); err != nil {
			t.Errorf("delete fixture company %d: %v", id, err)
		}
	})
}

// Each new server reloads tasks left by earlier tests in the package database.
// Check the actual fixtures after their cleanups, not a wall-clock threshold.
func TestTaskFixtureCleanup(t *testing.T) {
	// Server startup replays the outbox for every existing task. Keep this
	// second run of the fixtures away from the package's shared database.
	if strings.TrimSpace(os.Getenv("ARTEX_PG_DSN")) == "" {
		db.SkipNoPG(t)
	}
	isolateTimeoutTestDB(t)
	// Check the driver's effective database before opening it: DSN parameters
	// can override the temporary database name in the URL path.
	dsn := os.Getenv("ARTEX_PG_DSN")
	u, urlErr := url.Parse(dsn)
	cfg, err := pgx.ParseConfig(dsn)
	if urlErr != nil || err != nil || u.Path != "/"+cfg.Database {
		t.Skip("requires a PostgreSQL test URL with the database selected by its path")
	}
	pg := openTaskFixtureDB(t)

	// Even on a fresh database a blanket cleanup must fail this test.
	existing, err := pg.CreateTaskWithOptions("unrelated task", "fixture isolation", db.TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	deleteTaskOnCleanup(t, pg, existing.ID)
	if err := pg.SetStatus(existing.ID, "done"); err != nil {
		t.Fatal(err)
	}

	// Count physical rows too: ListTasks hides soft deletes and the outbox
	// can survive deletion of the task that owned it.
	type fixtureRows struct {
		tasks, preserved, outbox, companies, assets int
	}
	snapshot := func(t *testing.T) fixtureRows {
		t.Helper()
		var rows fixtureRows
		if err := pg.QueryRow(`
			SELECT count(*), count(*) FILTER (WHERE id=$1 AND deleted_at IS NULL),
			       (SELECT count(*) FROM activity_outbox),
			       (SELECT count(*) FROM companies),
			       (SELECT count(*) FROM assets)
			FROM tasks`, existing.ID).Scan(&rows.tasks, &rows.preserved, &rows.outbox, &rows.companies, &rows.assets); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	want := snapshot(t)
	if want.tasks != 1 || want.preserved != 1 {
		t.Fatalf("expected just the unrelated task in the isolated database, got %+v", want)
	}
	for _, tc := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"scope drift", TestSandboxScopeDriftBlockedAcrossProxyWebFetchAndBrowser},
		{"company scope", TestTaskSandboxRunInfoIncludesCompanyScope},
		{"startup replay", TestStartupReplayRetryStoresAContendedOutbox},
		{"bounded replay", TestStartupReplayRetryIsBounded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Registered first, so this check runs after all fixture cleanups.
			t.Cleanup(func() {
				if t.Skipped() {
					t.Error("fixture skipped after the test database was opened")
				}
				if got := snapshot(t); got != want {
					t.Errorf("rows after cleanup = %+v, want %+v", got, want)
				}
			})
			tc.run(t)
		})
	}
}
