package db

import (
	"context"
	"strconv"
	"testing"
	"time"
)

func TestAgentScopeWriteNeedsOneConnection(t *testing.T) {
	d, err := Open(scratchDSN(t, "scope_one_conn"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	task, err := d.CreateTaskWithOptions("one conn", "goal", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	as := d.Assets()
	if _, err := as.AddOperatorScope(task.ID, "root_domain", "example.com", "operator"); err != nil {
		t.Fatal(err)
	}
	d.SetMaxOpenConns(1)
	done := make(chan error, 1)
	go func() {
		_, err := as.AddAgentScope(task.ID, "subdomain", "elsewhere.example.org", "agent", "agent")
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("AddAgentScope waited for a second pool connection while holding its transaction")
	}
}

func TestAgentScopeCompanyCoverageErrorMarksExpanded(t *testing.T) {
	d, err := Open(scratchDSN(t, "scope_company_cov_err"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	coID, _, _, _, _, err := d.Companies().CreateCompanyWithScope("Cov Co", "", []ScopeInput{{Kind: "domain", Value: "cov.example.test"}}, "test", true)
	if err != nil {
		t.Fatal(err)
	}
	task, err := d.CreateTaskWithOptions("company coverage error", "goal", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	as := d.Assets()
	if _, err := as.AddOperatorScope(task.ID, "company", strconv.FormatInt(coID, 10), "operator grant"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`ALTER TABLE company_scope RENAME TO company_scope_unavailable`); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := d.Exec(`ALTER TABLE company_scope_unavailable RENAME TO company_scope`); err != nil {
			t.Errorf("restore company_scope: %v", err)
		}
	}()
	ts, err := as.AddAgentScope(task.ID, "subdomain", "api.elsewhere.example.test", "agent", "agent")
	if err != nil {
		t.Fatalf("the proposal was not stored after a failed coverage read: %v", err)
	}
	if !ts.Expanded || ts.ApprovedByOperator {
		t.Fatalf("proposal = %+v, want stored as an unapproved expansion", ts)
	}
}

func TestRetargetDecisionLockWaitHonorsContext(t *testing.T) {
	d, err := Open(scratchDSN(t, "retarget_lock_ctx"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	task, err := d.CreateTaskWithOptions("retarget ctx", "goal https://old.example.com", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Assets().AddOperatorScope(task.ID, "root_domain", "example.com", "operator"); err != nil {
		t.Fatal(err)
	}
	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback() //nolint:errcheck
	if err := lockTaskScopeDecisions(context.Background(), tx, task.ID); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := d.RetargetTask(ctx, task.ID, "old.example.com", "https://new.example.com")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the retarget went through while a scope edit held the lock")
		}
		if ctx.Err() == nil {
			t.Fatalf("the retarget failed before its context ended: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the retarget kept waiting for the decision lock after its context ended")
	}
}

// An operator approving a pending company takes the tasks row before any
// task_scope row, so a deletion holding the decision lock is not left waiting
// for that company row while a retarget holds the tasks row.
func TestOperatorCompanyApprovalLocksTaskFirst(t *testing.T) {
	d, err := Open(scratchDSN(t, "operator_company_lock_order"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	coID, _, _, _, _, err := d.Companies().CreateCompanyWithScope("Order Co", "", []ScopeInput{{Kind: "domain", Value: "order.example.test"}}, "test", true)
	if err != nil {
		t.Fatal(err)
	}
	task, err := d.CreateTaskWithOptions("company lock order", "goal", TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	as := d.Assets()
	if _, err := as.AddAgentScope(task.ID, "company", strconv.FormatInt(coID, 10), "agent", "agent"); err != nil {
		t.Fatal(err)
	}
	var linkID int64
	if err := d.QueryRow(`SELECT id FROM task_scope WHERE task_id=$1 AND kind='company'`, task.ID).Scan(&linkID); err != nil {
		t.Fatal(err)
	}

	// What a retarget holds while it waits for the decision lock.
	holder, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback() //nolint:errcheck
	if _, err := holder.Exec(`SELECT 1 FROM tasks WHERE id=$1 FOR UPDATE`, task.ID); err != nil {
		t.Fatal(err)
	}
	approvedCh := make(chan error, 1)
	go func() {
		_, err := as.AddOperatorScope(task.ID, "company", strconv.FormatInt(coID, 10), "operator")
		approvedCh <- err
	}()
	time.Sleep(300 * time.Millisecond)
	deleted := make(chan error, 1)
	go func() {
		_, err := as.DeleteTaskScope(task.ID, linkID)
		deleted <- err
	}()
	select {
	case err := <-deleted:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the deletion waited for a company row held by an approval that waits for the tasks row")
	}
	if err := holder.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-approvedCh:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the approval did not proceed after the tasks row was released")
	}
}
