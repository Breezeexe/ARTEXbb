package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

var ErrTaskPolicy = errors.New("task has no current program authorization")

// Share the live checks with the statements that admit work. Both refer
// to public.tasks AS t, never to a cached decision or a transcript.
const taskPolicyVersionCurrent = `CASE WHEN t.policy_version_id IS NOT NULL THEN
    (t.policy_version_id OPERATOR(pg_catalog.=) public.current_program_policy(t.company_id)) IS TRUE
ELSE
    NOT EXISTS (SELECT 1 FROM public.company_policy_versions v WHERE v.company_id OPERATOR(pg_catalog.=) t.company_id)
END`

const taskPolicyScopeCompatible = `NOT EXISTS (
    SELECT 1 FROM public.task_scope s
    WHERE s.task_id OPERATOR(pg_catalog.=) t.id AND s.kind OPERATOR(pg_catalog.=) 'company' AND s.approved_by_operator
      AND (t.policy_version_id IS NOT NULL OR EXISTS (
          SELECT 1 FROM public.company_policy_versions v WHERE v.company_id OPERATOR(pg_catalog.=) s.company_id
      ))
)`

const taskPolicyCurrent = taskPolicyVersionCurrent + " AND " + taskPolicyScopeCompatible

// CheckTaskPolicy is a veto, not a grant. Re-read from the primary at the
// point of use; neither a task snapshot nor a legacy company grant is proof
// of authority under versioned rules.
func (d *DB) CheckTaskPolicy(ctx context.Context, taskID int64) error {
	return d.CheckTaskDispatch(ctx, taskID, false)
}

// CheckTaskDispatch also refuses to export versioned grants to a detached
// worker or an offline overlay: neither can observe a later revocation.
func (d *DB) CheckTaskDispatch(ctx context.Context, taskID int64, exportingGrants bool) error {
	if d == nil || d.DB == nil || taskID <= 0 {
		return ErrTaskPolicy
	}
	var current, scopeOK bool
	var company, version sql.NullInt64
	err := d.QueryRowContext(ctx, `
SELECT `+taskPolicyVersionCurrent+`, `+taskPolicyScopeCompatible+`, t.company_id, t.policy_version_id
FROM public.tasks t WHERE t.id OPERATOR(pg_catalog.=) $1 AND t.deleted_at IS NULL`, taskID).Scan(&current, &scopeOK, &company, &version)
	if err != nil {
		return errPolicyStorage
	}
	if !current || !scopeOK {
		if !version.Valid {
			return ErrTaskPolicy // never infer an owner or revision for a legacy task
		}
		reason := "policy_inactive"
		if current {
			reason = "scope_conflict"
		}
		return d.auditTaskVeto(ctx, taskID, company.Int64, version.Int64, reason, ErrTaskPolicy)
	}
	if exportingGrants && version.Valid {
		return d.auditTaskVeto(ctx, taskID, company.Int64, version.Int64, "live_check_required",
			errors.New("program actions require a live policy check"))
	}
	return nil
}

// CheckConversationPolicy rechecks retest and trigger sources even when
// the interactive target gate uses the conversation's own pins.
func (d *DB) CheckConversationPolicy(ctx context.Context, conversationID int64) error {
	if d == nil || d.DB == nil || conversationID <= 0 {
		return ErrTaskPolicy
	}
	var agentKey string
	var taskID sql.NullInt64
	var missingSource bool
	var sources []byte
	err := d.QueryRowContext(ctx, `
SELECT c.agent_key, f.task_id, c.agent_key OPERATOR(pg_catalog.=) $2 AND f.id IS NULL, pg_catalog.to_json(c.trigger_task_ids)
FROM public.conversations c
LEFT JOIN public.finding_retests r ON r.conversation_id OPERATOR(pg_catalog.=) c.id
LEFT JOIN public.findings f ON f.id OPERATOR(pg_catalog.=) r.finding_id
WHERE c.id OPERATOR(pg_catalog.=) $1`, conversationID, FindingRetestAgentKey).Scan(&agentKey, &taskID, &missingSource, &sources)
	if err != nil {
		return errPolicyStorage
	}
	if agentKey == CodexAcademyAgentKey && !d.academyLeaseCurrent(conversationID) {
		return ErrTaskPolicy
	}
	// A standalone conversation or a legacy finding can have no task.
	// Neither a missing retest source nor NULL (unknown legacy origin)
	// may be treated as an explicitly independent conversation ([]).
	var ids []int64
	if missingSource || sources == nil || json.Unmarshal(sources, &ids) != nil || ids == nil {
		return ErrTaskPolicy
	}
	for _, id := range ids {
		if stopped, err := d.TaskStopped(id); err != nil || stopped {
			return ErrTaskPolicy
		}
		if err := d.CheckTaskPolicy(ctx, id); err != nil {
			return err
		}
	}
	if !taskID.Valid {
		return nil
	}
	return d.CheckTaskPolicy(ctx, taskID.Int64)
}
