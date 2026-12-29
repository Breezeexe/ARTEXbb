package db

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func assertNoTurboSchema(t *testing.T, d *DB) {
	t.Helper()
	var columns int
	if err := d.QueryRow(`SELECT count(*) FROM information_schema.columns
WHERE table_schema=current_schema() AND table_name IN ('tasks','conversations') AND column_name='turbo'`).Scan(&columns); err != nil || columns != 0 {
		t.Fatalf("remaining flags: %d, err=%v", columns, err)
	}
	var check string
	if err := d.QueryRow(`SELECT pg_get_constraintdef(oid) FROM pg_constraint
WHERE conrelid='task_scope'::regclass AND conname='task_scope_source_check'`).Scan(&check); err != nil || strings.Contains(check, "turbo") {
		t.Fatalf("scope constraint: %q, err=%v", check, err)
	}
}

func TestRemoveTurboFresh(t *testing.T) {
	dsn := scratchDSN(t, "no_turbo")
	d, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	assertNoTurboSchema(t, d)
	on := true
	task, err := d.CreateTaskWithOptions("fresh", "goal", TaskCreateOptions{TargetGate: &on})
	if err != nil {
		t.Fatal(err)
	}
	task, err = d.UpdateTask(task.ID, TaskPatch{Pinned: &on})
	if err != nil || !task.Pinned || !task.TargetGate {
		t.Fatalf("task patch: %+v, %v", task, err)
	}
	conv, err := d.CreateConversationGated("auto", "fresh", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	conv, err = d.UpdateConversation(conv.ID, ConversationPatch{Pinned: &on})
	if err != nil || !conv.TargetGate || !conv.Pinned {
		t.Fatalf("conversation patch: %+v, %v", conv, err)
	}
	if err := d.CheckConversationPolicy(t.Context(), conv.ID); err != nil {
		t.Fatal("new standalone conversation rejected:", err)
	}
	for _, v := range []any{task, conv, TargetGatePosture{}} {
		b, err := json.Marshal(v)
		if err != nil || strings.Contains(string(b), "turbo") {
			t.Fatalf("unexpected JSON: %s, %v", b, err)
		}
	}
	if _, err := d.Exec(`INSERT INTO task_scope(task_id,kind,domain,source) VALUES($1,'subdomain','bad.test','turbo')`, task.ID); err == nil {
		t.Fatal("retired scope source accepted")
	}
	if _, err := d.Exec(`INSERT INTO intercept_pending(task_id,tool_name,status,decided_by,decided_at)
VALUES($1,'classic','allowed','turbo',now())`, strconv.FormatInt(task.ID, 10)); err == nil {
		t.Fatal("fresh database accepted a new Turbo decision")
	}
	if history, err := d.RetiredTaskScope(t.Context(), task.ID); err != nil || len(history) != 0 {
		t.Fatalf("unexpected scope history: %+v, %v", history, err)
	}
	if _, err := d.Assets().AddOperatorScope(task.ID, "root_domain", "example.com", "manual"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Assets().AddAgentScope(task.ID, "subdomain", "agent.example.com", "request", "agent"); err != nil {
		t.Fatal(err)
	}
	if err := d.Assets().AddAutoScope(task.ID, "subdomain", "auto.example.com", "", ""); err != nil {
		t.Fatal(err)
	}
	rows, err := d.Assets().ListTaskScope(task.ID)
	if err != nil || len(rows) != 3 {
		t.Fatalf("scope rows: %+v, %v", rows, err)
	}
	for _, row := range rows {
		if row.ApprovedByOperator != (row.Source == "manual") {
			t.Errorf("unexpected approval: %+v", row)
		}
	}
	classic, err := d.CreateInterceptPending(0, conv.ID, "", "test", "test", nil, "ask")
	if err != nil {
		t.Fatal(err)
	}
	target, _, err := d.FindOrCreateTargetRequest(TargetRequest{
		Scope: TargetScopeRef{TaskID: task.ID}, Host: "pending.test",
		Audit: &InterceptAudit{Targets: []InterceptTarget{{Host: "pending.test", ResolvedIPs: []string{"192.0.2.1"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := d.ResolveIntercept(classic, "allowed", "allow", "", "turbo"); err == nil || ok {
		t.Fatal("generic decision accepted the retired actor")
	}
	for _, id := range []int64{classic, target} {
		row, err := d.GetInterceptPending(id)
		if err != nil || row == nil || row.Status != "pending" || row.DecidedBy != "" {
			t.Fatalf("request changed: %+v, %v", row, err)
		}
	}
	if pin, ok, err := d.ResolveTargetRequest(target, true, "operator", ""); !ok || err != nil || pin == nil || pin.DecidedBy != "operator" {
		t.Fatalf("manual approval failed: %+v, %v, %v", pin, ok, err)
	}
	if ok, err := d.ResolveIntercept(classic, "denied", "deny", "operator", "human"); !ok || err != nil {
		t.Fatalf("manual denial failed: %v, %v", ok, err)
	}
	before := assertEmbeddedApplied(t, d)
	d.Close()
	assertReopenIsNoop(t, dsn, before)
	d, err = Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	assertNoTurboSchema(t, d)
}

// Build the old database using the actual published migrations. In particular
// 0040, not the current schema.sql, must install the old default and constraint.
func TestRemoveTurboUpgrade(t *testing.T) {
	dsn := scratchDSN(t, "retire_0050")
	d, err := openWithMigrations(dsn, migrationsThrough(t, 49))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	task, err := d.CreateTaskWithOptions("upgrade", "goal", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// Seed only columns present at 0049, not the current conversation writer.
	var conv Conversation
	if err := d.QueryRow(`INSERT INTO conversations(agent_key,title) VALUES('auto','legacy') RETURNING id`).Scan(&conv.ID); err != nil {
		t.Fatal(err)
	}
	var oldDefault bool
	if err := d.QueryRow(`SELECT turbo FROM conversations WHERE id=$1`, conv.ID).Scan(&oldDefault); err != nil || !oldDefault {
		t.Fatalf("0040 conversation default: %v, %v", oldDefault, err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := d.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`UPDATE tasks SET turbo=true WHERE id=$1`, task.ID)
	exec(`INSERT INTO task_scope(task_id,kind,domain,source,approved_by_operator) VALUES
($1,'subdomain','manual.test','manual',true),($1,'subdomain','retired.test','turbo',true),
($1,'subdomain','discovery.test','auto',true),($1,'subdomain','pending.test','agent',false)`, task.ID)
	exec(`INSERT INTO companies(name,nkey) VALUES ('keep','keep'),('retire','retire')`)
	exec(`INSERT INTO task_scope(task_id,kind,company_id,source,approved_by_operator)
SELECT $1,'company',id,CASE WHEN nkey='keep' THEN 'manual' ELSE 'turbo' END,true FROM companies`, task.ID)
	exec(`INSERT INTO task_scope_egress(task_id,kind,value,company_id)
SELECT $1,'domain',nkey||'.test',id FROM companies`, task.ID)
	exec(`INSERT INTO task_scope_egress(task_id,kind,value,company_id)
SELECT $1,'cidr','192.0.2.0/24',id FROM companies WHERE nkey='retire'`, task.ID)
	exec(`INSERT INTO intercept_pending(id,task_id,tool_name,status,decided_by,decided_at,audit) VALUES
(101,$1,'classic','allowed','turbo',now(),'{"effective_action":"allow","execution_status":"awaiting_result","run_id":"r","tool_use_id":"u"}'),
(102,$1,'manual','allowed','human',now(),'{"targets":[{"resolved_ips":["192.0.2.2"]}]}'),
(103,$1,'pending','pending','',NULL,NULL)`, strconv.FormatInt(task.ID, 10))
	exec(`INSERT INTO target_pins(task_id,host,version,pinned_ips,intercept_id,decided_by,status) VALUES
($1,'retired.test',1,'{192.0.2.1}',101,'turbo','active'),
($1,'manual.test',1,'{192.0.2.2}',102,'turbo','active'),
($1,'mixed.test',1,'{192.0.2.1}',101,'turbo','superseded'),
($1,'mixed.test',2,'{192.0.2.1,192.0.2.2}',102,'operator','active'),
($1,'prior.test',1,'{192.0.2.2}',102,'operator','superseded'),
($1,'prior.test',2,'{192.0.2.1,192.0.2.2}',101,'turbo','active'),
($1,'withdrawn.test',1,'{192.0.2.2}',102,'operator','superseded'),
($1,'withdrawn.test',2,'{192.0.2.2}',102,'operator','revoked'),
($1,'withdrawn.test',3,'{192.0.2.1}',101,'turbo','active')`, task.ID)
	exec(`INSERT INTO target_pins(conversation_id,host,pinned_ips,decided_by) VALUES($1,'orphan.test','{192.0.2.1}','turbo')`, conv.ID)
	history := func() string {
		t.Helper()
		var rows string
		if err := d.QueryRow(`SELECT jsonb_agg(i ORDER BY id)::text FROM intercept_pending i WHERE id IN (101,102,103)`).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	var oldScope string
	if err := d.QueryRow(`SELECT jsonb_agg(s ORDER BY id)::text FROM task_scope s
WHERE task_id=$1 AND source IN ('turbo','auto')`, task.ID).Scan(&oldScope); err != nil {
		t.Fatal(err)
	}
	before := history()
	// Force 0050's DELETE to fail. The audit must not outlive a rolled-back
	// upgrade, or a retry would keep stale snapshots instead of the originals.
	exec(`CREATE TABLE hold_scope (scope_id bigint REFERENCES task_scope(id));
INSERT INTO hold_scope SELECT id FROM task_scope WHERE source='turbo'`)
	if failed, err := Open(dsn); err == nil {
		failed.Close()
		t.Fatal("expected blocked deletion to interrupt 0050")
	} else if !strings.Contains(err.Error(), "0050_remove_turbo.sql") {
		t.Fatal(err)
	}
	var rolledBack bool
	if err := d.QueryRow(`SELECT to_regclass('retired_task_scope') IS NULL
AND EXISTS (SELECT 1 FROM task_scope WHERE source='turbo')
AND NOT EXISTS (SELECT 1 FROM schema_migrations WHERE version=50)`).Scan(&rolledBack); err != nil || !rolledBack {
		t.Fatalf("scope snapshot and removal were not atomic: %v, %v", rolledBack, err)
	}
	exec(`DROP TABLE hold_scope`)
	var applied []appliedMigration
	for range 2 {
		d.Close()
		d, err = Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		assertNoTurboSchema(t, d)
		if err := d.CheckConversationPolicy(t.Context(), conv.ID); !errors.Is(err, ErrTaskPolicy) {
			t.Fatalf("unknown legacy origin must not authorize a pending decision: %v", err)
		}
		if row, err := d.GetConversation(conv.ID); err != nil || row == nil || !row.RequiresSourceCheck || row.Title != "legacy" {
			t.Fatalf("lost legacy history or its mandatory source check: %+v, %v", row, err)
		}
		got := assertEmbeddedApplied(t, d)
		if applied != nil && !reflect.DeepEqual(got, applied) {
			t.Fatal("migration ledger changed on reopen")
		}
		applied = got
		if err := d.DecideInterceptPending(101, "denied"); err != nil {
			t.Fatal(err)
		}
		if err := d.CompleteIntercept(101, "r", "u", "success", "late", false); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Exec(`UPDATE intercept_pending SET decided_by='human' WHERE id=101`); err == nil {
			t.Fatal("historical record overwritten")
		}
		if _, err := d.Exec(`UPDATE intercept_pending SET agent_name='rewrite' WHERE id=101`); err == nil {
			t.Fatal("historical metadata overwritten")
		}
		if before != history() {
			t.Fatal("historical, manual or pending record changed")
		}
		var saved string
		if err := d.QueryRow(`SELECT jsonb_agg(snapshot ORDER BY scope_id)::text
FROM retired_task_scope WHERE task_id=$1`, task.ID).Scan(&saved); err != nil || saved != oldScope {
			t.Fatalf("scope audit changed: %s, %v", saved, err)
		}
		if _, err := d.Exec(`UPDATE retired_task_scope SET snapshot='{}' WHERE task_id=$1`, task.ID); err == nil {
			t.Fatal("scope history overwritten")
		}
		entries, err := d.RetiredTaskScope(t.Context(), task.ID)
		if err != nil {
			t.Fatal(err)
		}
		var frozen []string
		for _, entry := range entries {
			if entry.Kind == "company" && entry.Source == "turbo" {
				frozen = entry.FrozenValues
			}
		}
		if !slices.Equal(frozen, []string{"192.0.2.0/24", "retire.test"}) {
			t.Fatalf("lost frozen company history: %q", frozen)
		}
		detail, err := d.GetInterceptDetail(101)
		if err != nil || detail == nil || detail.DecidedBy != "turbo" || detail.Status != "allowed" {
			t.Fatalf("historical decision: %+v, %v", detail, err)
		}
		grants, err := d.TaskEgressGrants(task.ID)
		if err != nil || len(grants) != 2 || !slices.Contains(grants, ScopeEgress{"domain", "manual.test"}) || !slices.Contains(grants, ScopeEgress{"domain", "keep.test"}) {
			t.Fatalf("egress: %+v, %v", grants, err)
		}
		var keep, retired int
		if err := d.QueryRow(`SELECT count(*) FILTER (WHERE value='keep.test'),count(*) FILTER (WHERE value='retire.test') FROM task_scope_egress WHERE task_id=$1`, task.ID).Scan(&keep, &retired); err != nil || keep != 1 || retired != 0 {
			t.Fatalf("company snapshots: %d, %d, %v", keep, retired, err)
		}
		pins, err := d.ListTargetPins(TargetScopeRef{TaskID: task.ID})
		if err != nil || len(pins) != 11 {
			t.Fatalf("pin history: %+v, %v", pins, err)
		}
		for _, p := range pins {
			switch {
			case p.Host == "withdrawn.test" && p.Version < 3:
				if p.Status == "active" {
					t.Error("revived a withdrawn grant")
				}
			case p.Host == "retired.test", p.Host == "prior.test" && p.Version == 2, p.Host == "withdrawn.test":
				if p.Status != "revoked" || p.RevokedAt == nil || p.DecidedBy != "turbo" {
					t.Errorf("retired pin: %+v", p)
				}
			case p.Host == "mixed.test" && p.Version == 2:
				if p.Status != "superseded" || !slices.Equal(p.PinnedIPs, []string{"192.0.2.1", "192.0.2.2"}) {
					t.Errorf("rewrote original pin: %+v", p)
				}
			case (p.Host == "mixed.test" || p.Host == "prior.test") && p.Version == 1:
				if p.Status != "superseded" {
					t.Errorf("old pin changed: %+v", p)
				}
			default:
				if p.Status != "active" || p.InterceptID == nil || *p.InterceptID != 102 || !slices.Equal(p.PinnedIPs, []string{"192.0.2.2"}) {
					t.Errorf("human pin: %+v", p)
				}
			}
		}
		if pins, err := d.ActiveTargetPins(TargetScopeRef{ConversationID: conv.ID}, "orphan.test", 0); err != nil || len(pins) != 0 {
			t.Fatalf("conversation pin: %+v, %v", pins, err)
		}
	}
}

func TestRemoveTurboRetryWithPartialCapture(t *testing.T) {
	dsn := scratchDSN(t, "partial_capture")
	d, err := openWithMigrations(dsn, migrationsThrough(t, 49))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	task, err := d.CreateTaskWithOptions("retry", "goal", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// Older startup code might have committed an incomplete copy before
	// 0050 failed. The live pre-removal row is still authoritative.
	if _, err := d.Exec(`CREATE TABLE retired_task_scope (
task_id bigint REFERENCES tasks(id) ON DELETE CASCADE, scope_id bigint, snapshot jsonb NOT NULL,
PRIMARY KEY(task_id,scope_id))`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`WITH original AS (
INSERT INTO task_scope(task_id,kind,domain,source) VALUES($1,'subdomain','original.test','turbo')
RETURNING task_id,id)
INSERT INTO retired_task_scope SELECT task_id,id,'{}'::jsonb FROM original`, task.ID); err != nil {
		t.Fatal(err)
	}
	d.Close()
	d, err = Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	history, err := d.RetiredTaskScope(t.Context(), task.ID)
	if err != nil || len(history) != 1 || history[0].Source != "turbo" || history[0].Value != "original.test" {
		t.Fatalf("partial capture after retry: %+v, %v", history, err)
	}
}

func TestRemoveTurboArchiveRestore(t *testing.T) {
	d, err := Open(scratchDSN(t, "retired_archive"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	task, err := d.CreateTaskWithOptions("restore", "goal", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var raw []byte
	if err := tx.QueryRow(`SELECT json_agg(r) FROM (
SELECT row_number() OVER () AS id, $1::bigint AS task_id, 'subdomain' AS kind,
       source||'.test' AS domain, source, true AS approved_by_operator, false AS expanded, now() AS created_at
FROM unnest(ARRAY['turbo','manual','auto']) AS source) r`, task.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if _, err := restoreTaskScopes(tx, task.ID, raw); err != nil {
		t.Fatal(err)
	}
	var same bool
	if err := tx.QueryRow(`SELECT jsonb_agg(snapshot ORDER BY scope_id) =
    (SELECT jsonb_agg(r ORDER BY (r->>'id')::bigint)
     FROM jsonb_array_elements($2::jsonb) r WHERE r->>'source' <> 'manual')
FROM retired_task_scope WHERE task_id=$1`, task.ID, raw).Scan(&same); err != nil || !same {
		t.Fatalf("archived scope history mismatch: %v, %v", same, err)
	}
	var approved, proposals int
	if err := tx.QueryRow(`SELECT count(*) FILTER (WHERE source='manual' AND approved_by_operator),
count(*) FILTER (WHERE source='auto' AND NOT approved_by_operator) FROM task_scope WHERE task_id=$1`, task.ID).Scan(&approved, &proposals); err != nil || approved != 1 || proposals != 1 {
		t.Fatalf("restore approvals=%d proposals=%d err=%v", approved, proposals, err)
	}
	// The live DB keeps the snapshots even when the scope rows are archived.
	if _, err := tx.Exec(`INSERT INTO companies(name,nkey) VALUES ('keep','keep'),('skip','skip'),('gone','gone')`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO task_scope_egress(task_id,kind,value,company_id)
SELECT $1,'domain',nkey||'.test',id FROM companies`, task.ID); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(`SELECT json_agg(r) FROM (
SELECT id+10 AS id, $1::bigint AS task_id, 'company' AS kind, id AS company_id,
       CASE WHEN nkey='keep' THEN 'manual' ELSE 'turbo' END AS source,
       true AS approved_by_operator, false AS expanded, now() AS created_at FROM companies) r`, task.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`DELETE FROM companies WHERE nkey='gone'`); err != nil {
		t.Fatal(err)
	}
	warnings, err := restoreTaskScopes(tx, task.ID, raw)
	if err != nil || len(warnings) != 1 || !strings.Contains(warnings[0], "frozen") {
		t.Fatalf("missing archive history warning: %v, %v", warnings, err)
	}
	var missing int
	if err := tx.QueryRow(`SELECT count(*) FROM retired_task_scope WHERE task_id=$1
AND snapshot->>'kind'='company' AND snapshot->>'source'='turbo' AND frozen_egress='null'::jsonb`, task.ID).Scan(&missing); err != nil || missing != 1 {
		t.Fatalf("deleted company history: %d, %v", missing, err)
	}
	var snapshots string
	if err := tx.QueryRow(`SELECT string_agg(value, ',') FROM task_scope_egress WHERE task_id=$1`, task.ID).Scan(&snapshots); err != nil || snapshots != "keep.test" {
		t.Fatalf("restored snapshots: %s, %v", snapshots, err)
	}
	if err := tx.QueryRow(`SELECT frozen_egress->0->>'value' FROM retired_task_scope
WHERE task_id=$1 AND snapshot->>'kind'='company' AND frozen_egress->0 IS NOT NULL`, task.ID).Scan(&snapshots); err != nil || snapshots != "skip.test" {
		t.Fatalf("archived company history: %q, %v", snapshots, err)
	}
}

// A workspace already past 0050 can still have Turbo decision history.
// Neither the upgrade nor a cold round trip may infer deleted scope from it.
func TestRemoveTurboExistingHistory(t *testing.T) {
	dsn := scratchDSN(t, "past_0050")
	d, err := openWithMigrations(dsn, migrationsThrough(t, 62))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	task, err := d.CreateTaskWithOptions("past 0050", "archive", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	owner := strconv.FormatInt(task.ID, 10)
	if _, err := d.Exec(`INSERT INTO intercept_pending(id,task_id,tool_name,status,decided_by,decided_at,audit) VALUES
(101,$1,'old','allowed','turbo',now(),'{"effective_action":"allow","execution_status":"awaiting_result"}'),
(102,$1,'manual','denied','human',now(),'{"approver":"operator","effective_action":"deny"}'),
(103,$1,'pending','pending','',NULL,NULL)`, owner); err != nil {
		t.Fatal(err)
	}
	history := func() string {
		t.Helper()
		var rows string
		if err := d.QueryRow(`SELECT jsonb_agg(i ORDER BY id)::text FROM intercept_pending i WHERE id IN (101,102)`).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	before := history()
	archive, snapshot, records := archiveTargetTask(t, d, task.ID)
	d.Close()
	d, err = Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	blocked := func(taskID, status, decidedAt string) {
		t.Helper()
		_, err := d.Exec(`INSERT INTO intercept_pending(task_id,tool_name,status,decided_by,created_at,decided_at)
VALUES($1,'old',$2,'turbo','2020-01-01',$3::text::timestamptz)`, taskID, status, decidedAt)
		var state interface{ SQLState() string }
		if !errors.As(err, &state) || state.SQLState() != "23514" {
			t.Fatalf("expected read-only constraint, got %v", err)
		}
	}
	blocked(owner, "allowed", "2020-01-01")
	if _, err := d.QueueTaskArchiveRestore(archive); err != nil {
		t.Fatal(err)
	}
	if job, err := d.ClaimTaskArchiveJob(t.Context()); err != nil || job == nil || job.ID != archive {
		t.Fatalf("restore claim: %+v, %v", job, err)
	}
	blocked(strconv.FormatInt(task.ID+1, 10), "allowed", "2020-01-01")
	blocked(owner, "allowed", "infinity")
	blocked(owner, "pending", "2020-01-01")
	// Even a backdated decision for this task is not in the archive.
	blocked(owner, "allowed", "2020-01-01")
	if _, err := d.RestoreTaskArchiveWithLLMRecords(archive, snapshot, 0, records); err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteTaskArchiveRestore(archive); err != nil {
		t.Fatal(err)
	}
	d.Close()
	d, err = Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if history() != before {
		t.Fatal("archiving or reopening rewrote a settled decision")
	}
	var staged int
	if err := d.QueryRow(`SELECT count(*) FROM public.retired_restore_rows`).Scan(&staged); err != nil || staged != 0 {
		t.Fatalf("leftover restore records: %d, %v", staged, err)
	}
	if row, err := d.GetInterceptPending(103); err != nil || row == nil || row.Status != "timeout" || row.DecidedBy != "system" {
		t.Fatalf("archived open request did not time out: %+v, %v", row, err)
	}
	if scope, err := d.RetiredTaskScope(t.Context(), task.ID); err != nil || len(scope) != 0 {
		t.Fatalf("invented scope history: %+v, %v", scope, err)
	}
	if grants, err := d.TaskEgressGrants(task.ID); err != nil || len(grants) != 0 {
		t.Fatalf("restored a grant: %+v, %v", grants, err)
	}
	if pins, err := d.ListTargetPins(TargetScopeRef{TaskID: task.ID}); err != nil || len(pins) != 0 {
		t.Fatalf("restored a pin: %+v, %v", pins, err)
	}
}
