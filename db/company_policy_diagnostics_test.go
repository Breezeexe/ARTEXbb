package db

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestCompanyPolicyDiagnostics(t *testing.T) {
	dsn := scratchDSN(t, "pol_diagnostics")
	observer, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close()
	pool, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	exec := func(pool *sql.DB, stmt string) {
		t.Helper()
		if _, err := pool.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	var pid int
	if err := pool.QueryRow("SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}
	activity := func() string {
		t.Helper()
		var stmt string
		if err := observer.QueryRow("SELECT query FROM pg_stat_activity WHERE pid = $1", pid).Scan(&stmt); err != nil {
			t.Fatal(err)
		}
		return stmt
	}
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	id := hex.EncodeToString(nonce[:])
	sentinel := "wp09_private_" + id
	d := (&DB{DB: pool}).Companies()
	company := policyTestCompany(t, observer, "company")
	actor := policyTestActor(t, observer, "operator")
	toApprove := createTestPolicy(t, d, company, policyTestDraft())
	toRevoke := createTestPolicy(t, d, company, policyTestDraft())
	if err := d.ApprovePolicyVersion(toRevoke.ProgramPolicyRef, actor, "fixture"); err != nil {
		t.Fatal(err)
	}
	approved := getTestPolicy(t, d, company, toRevoke.PolicyVersionID).ProgramPolicyRef

	countRows := func() [2]int {
		t.Helper()
		var n [2]int
		if err := observer.QueryRow(`SELECT
			(SELECT count(*) FROM public.company_policy_versions),
			(SELECT count(*) FROM public.company_policy_decisions)`).Scan(&n[0], &n[1]); err != nil {
			t.Fatal(err)
		}
		return n
	}
	baseline := countRows()
	var readLogs func() string
	if os.Getenv("ARTEX_WP09_LOG_CAPTURE") == "1" {
		readLogs = startPolicyLogCapture(t, observer, id)
	}
	sqlObserved, leakedGo := false, false
	check := func(name string, test func() error) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			exec(pool, "DO $$ BEGIN PERFORM 1; END $$")
			before := activity()
			if !strings.Contains(before, "DO $$ BEGIN PERFORM 1; END $$") {
				t.Fatal("pg_stat_activity did not observe the probe control statement")
			}
			err := test()
			after := activity()
			// Don't print the raw error or query text: a failure could expose input.
			if err == nil {
				t.Error("invalid input accepted")
			} else if strings.Contains(err.Error(), sentinel) {
				leakedGo = true
				t.Error("Go error disclosed input")
			}
			if before != after || strings.Contains(after, sentinel) {
				sqlObserved = true
				t.Error("invalid input reached PostgreSQL")
			}
		})
	}
	checkDraft := func(name string, change func(*PolicyDraft)) {
		check(name, func() error {
			draft := policyTestDraft()
			draft.SourceDocument = sentinel
			change(&draft)
			_, err := d.CreatePolicyDraft(company, draft)
			return err
		})
	}
	for _, array := range []bool{false, true} {
		name, open, close := "normalized", "", ""
		if array {
			name, open, close = "ambiguities", "[", "]"
		}
		for test, bad := range map[string]string{
			"NUL_value":         fmt.Sprintf(`{"%s":"\u0000"}`, sentinel),
			"NUL_key":           fmt.Sprintf(`{"%s\u0000":true}`, sentinel),
			"invalid_UTF8":      fmt.Sprintf(`{"%s":"%s"}`, sentinel, "\xff"),
			"lone_high":         fmt.Sprintf(`{"%s":"\ud800"}`, sentinel),
			"lone_low":          fmt.Sprintf(`{"%s":"\udc00"}`, sentinel),
			"invalid_pair":      fmt.Sprintf(`{"%s":"\ud800\u1234"}`, sentinel),
			"extreme_number":    fmt.Sprintf(`{"%s":1e131072}`, sentinel),
			"extreme_fraction":  fmt.Sprintf(`{"%s":1e-16384}`, sentinel),
			"malformed":         fmt.Sprintf(`{"%s":`, sentinel),
			"raw_NUL_in_string": fmt.Sprintf(`{"%s":"%s"}`, sentinel, "\x00"),
		} {
			checkDraft(name+"/"+test, func(draft *PolicyDraft) {
				raw := json.RawMessage(open + bad + close)
				if array {
					draft.Ambiguities = raw
				} else {
					draft.NormalizedPolicy = raw
				}
			})
		}
		for test, raw := range map[string]string{
			"trailing": open + fmt.Sprintf(`{"%s":true}`, sentinel) + close + " null",
			"root":     fmt.Sprintf("%q", sentinel),
		} {
			checkDraft(name+"/"+test, func(draft *PolicyDraft) {
				if array {
					draft.Ambiguities = json.RawMessage(raw)
				} else {
					draft.NormalizedPolicy = json.RawMessage(raw)
				}
			})
		}
	}
	for kind, bad := range map[string]string{"NUL": sentinel + "\x00", "invalid_UTF8": sentinel + "\xff"} {
		for name, field := range map[string]func(*PolicyDraft) *string{
			"version_label":   func(p *PolicyDraft) *string { return &p.VersionLabel },
			"source_type":     func(p *PolicyDraft) *string { return &p.SourceType },
			"source_url":      func(p *PolicyDraft) *string { return &p.SourceURL },
			"source_document": func(p *PolicyDraft) *string { return &p.SourceDocument },
			"created_by":      func(p *PolicyDraft) *string { return &p.CreatedBy },
		} {
			checkDraft(name+"/"+kind, func(p *PolicyDraft) { *field(p) = bad })
		}
		check("approve_reason/"+kind, func() error { return d.ApprovePolicyVersion(toApprove.ProgramPolicyRef, actor, bad) })
		check("revoke_reason/"+kind, func() error { return d.RevokePolicyVersion(approved, actor, bad) })
	}
	changed := countRows() != baseline
	t.Logf("sql_statement_observed=%t", sqlObserved)
	if readLogs != nil {
		leaked := strings.Contains(readLogs(), sentinel)
		t.Logf("sentinel_in_postgres_log=%t", leaked)
		if leaked {
			t.Error("PostgreSQL diagnostics disclosed input")
		}
	} else {
		t.Log("PostgreSQL log capture not requested")
	}
	t.Logf("sentinel_in_go_error=%t", leakedGo)
	t.Logf("row_created=%t", changed)
	if changed {
		t.Error("invalid inputs changed the version or decision count")
	}

	// Escaped surrogate pairs and literal emoji must retain their JSON and
	// hashing semantics; actual UTF-8 bytes must survive in text.
	draft := policyTestDraft()
	draft.SourceDocument = "policy 😃"
	draft.NormalizedPolicy = json.RawMessage(`{"\ud83d\ude03":"😃","n":9007199254740993}`)
	draft.Ambiguities = json.RawMessage(`["\ud83d\ude03"]`)
	escaped := createTestPolicy(t, d, company, draft)
	draft.NormalizedPolicy = json.RawMessage(`{"😃":"\ud83d\ude03","n":9007199254740993}`)
	draft.Ambiguities = json.RawMessage(`["😃"]`)
	literal := createTestPolicy(t, d, company, draft)
	if escaped.ContentSHA256 != literal.ContentSHA256 {
		t.Error("equivalent escaped and literal Unicode changed the digest")
	}
	got := getTestPolicy(t, d, company, escaped.PolicyVersionID)
	if got.SourceDocument != draft.SourceDocument || !strings.Contains(string(got.NormalizedPolicy), "9007199254740993") ||
		!strings.Contains(string(got.NormalizedPolicy), `"😃": "😃"`) || string(got.Ambiguities) != `["😃"]` {
		t.Error("stored policy did not preserve Unicode and JSON data")
	}
}

// Capture a bounded log window with positive controls so empty/missing logs
// cannot satisfy the confidentiality check. Enable only on a disposable DB
// with logging_collector and a test admin permitted to read its own logs.
func startPolicyLogCapture(t *testing.T, d *DB, id string) func() string {
	t.Helper()
	var path string
	var offset int64
	if err := d.QueryRow(`SELECT pg_current_logfile(), (pg_stat_file(pg_current_logfile())).size`).Scan(&path, &offset); err != nil {
		t.Fatalf("PostgreSQL log capture setup: %v", err)
	}
	start, end := "wp09_start_"+id, "wp09_end_"+id
	emit := func(mark string) {
		t.Helper()
		if _, err := d.Exec("DO $$ BEGIN RAISE LOG '" + mark + "'; END $$"); err != nil {
			t.Fatal(err)
		}
	}
	emit(start)
	return func() string {
		t.Helper()
		emit(end)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			var current, log string
			if err := d.QueryRow("SELECT pg_current_logfile(), pg_read_file($1,$2,1048576)", path, offset).Scan(&current, &log); err != nil {
				t.Fatal(err)
			}
			if current != path {
				t.Fatal("PostgreSQL log rotated during capture")
			}
			from, to := strings.Index(log, "LOG:  "+start), strings.Index(log, "LOG:  "+end)
			if from >= 0 && to > from {
				return log[from:to]
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("PostgreSQL log capture did not observe both positive controls")
		return ""
	}
}
