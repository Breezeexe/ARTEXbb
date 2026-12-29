package db

import (
	"errors"
	"testing"
)

func TestTaskPolicyBindingSurvivesArchive(t *testing.T) {
	d := policyTestDB(t, "task_policy")
	actor := policyTestActor(t, d, "operator")
	company := policyTestCompany(t, d, "program")
	other := policyTestCompany(t, d, "other")
	v := createTestPolicy(t, d.Companies(), company, policyTestDraft())
	create := func(owner, version int64) (int64, error) {
		var taskID int64
		err := d.QueryRow(`
WITH e AS (INSERT INTO public.explorations(goal) VALUES ('local') RETURNING id)
INSERT INTO public.tasks(description, goal, exploration_id, company_id, policy_version_id)
SELECT 'fixture', 'local', e.id, $1, $2 FROM e RETURNING id`, owner, version).Scan(&taskID)
		return taskID, err
	}
	if _, err := create(company, v.PolicyVersionID); err == nil {
		t.Fatal("bound a draft")
	}
	if err := d.Companies().insertTestApproval(v.ProgramPolicyRef, actor, "approved"); err != nil {
		t.Fatal(err)
	}
	if _, err := create(other, v.PolicyVersionID); err == nil {
		t.Fatal("bound a different program's approval")
	}
	taskID, err := create(company, v.PolicyVersionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.CheckTaskPolicy(t.Context(), taskID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec("UPDATE public.tasks SET policy_version_id=NULL WHERE id=$1", taskID); err == nil {
		t.Fatal("removed a binding")
	}
	id, snapshot, records := archiveTargetTask(t, d, taskID)
	v = getTestPolicy(t, d.Companies(), company, v.PolicyVersionID)
	if err := d.Companies().insertTestRevocation(v.ProgramPolicyRef, actor, "revoked while archived"); err != nil {
		t.Fatal(err)
	}
	if _, err := create(company, v.PolicyVersionID); err == nil {
		t.Fatal("bound a revoked revision")
	}
	if _, err := d.QueueTaskArchiveRestore(id); err != nil {
		t.Fatal(err)
	}
	if job, err := d.ClaimTaskArchiveJob(t.Context()); err != nil || job == nil || job.ID != id {
		t.Fatalf("restore claim = %+v, %v", job, err)
	}
	if _, err := d.RestoreTaskArchiveWithLLMRecords(id, snapshot, 0, records); err != nil {
		t.Fatal(err)
	}
	var owner, version int64
	if err := d.QueryRow("SELECT company_id, policy_version_id FROM public.tasks WHERE id=$1", taskID).Scan(&owner, &version); err != nil || owner != company || version != v.PolicyVersionID {
		t.Fatalf("restored binding = (%d, %d), err=%v", owner, version, err)
	}
	if err := d.CheckTaskPolicy(t.Context(), taskID); !errors.Is(err, ErrTaskPolicy) {
		t.Fatalf("restored task must retain revoked binding: %v", err)
	}
}
