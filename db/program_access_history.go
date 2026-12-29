package db

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Vetoes happen before there is an approval request. Use the immutable
// binding read by the check, not today's policy. A failed audit write can
// never turn a denial into success; passing a veto is not itself a grant.
func (d *DB) auditTaskVeto(ctx context.Context, taskID, companyID, versionID int64, reason string, denial error) error {
	_, err := d.ExecContext(ctx, `
INSERT INTO public.program_access_history
    (company_id, policy_version_id, task_id, decided_at, source, action, outcome, reason)
VALUES ($1, $2, $3, pg_catalog.clock_timestamp(), 'system', 'policy', 'denied', $4)`,
		companyID, versionID, taskID, reason)
	if err != nil {
		return errors.Join(denial, errPolicyStorage)
	}
	return denial
}

// AccessEvent is a historical observation, not a ProgramPolicyRef or a grant.
// All labels are closed codes, never document text or request payloads.
type AccessEvent struct {
	ID              int64     `json:"id"`
	CompanyID       int64     `json:"company_id"`
	PolicyVersionID int64     `json:"policy_version_id"`
	Revision        int64     `json:"revision"`
	DecidedAt       time.Time `json:"decided_at"`
	Source          string    `json:"source"`
	Action          string    `json:"action"`
	Outcome         string    `json:"outcome"`
	Reason          string    `json:"reason"`
	TaskID          int64     `json:"task_id,omitempty"`
	RequestID       int64     `json:"request_id,omitempty"`
	TargetRef       string    `json:"target_ref,omitempty"`
}

type AccessHistory struct {
	Events     []AccessEvent `json:"events"`
	NextBefore int64         `json:"next_before,omitempty"`
}

func (s *PolicyStore) ProgramAccessHistory(companyID, before int64) (AccessHistory, error) {
	const pageSize = 50
	if err := s.LockCompany(companyID); err != nil {
		return AccessHistory{}, err
	}
	// Resolve the cursor under the same owner. Both halves of the ordering
	// key are immutable, even when many decisions share one transaction time.
	var cutoff time.Time
	if before != 0 {
		err := s.query.QueryRowContext(s.ctx, `
SELECT decided_at FROM public.program_access_history
WHERE company_id OPERATOR(pg_catalog.=) $1 AND id OPERATOR(pg_catalog.=) $2`, companyID, before).Scan(&cutoff)
		if err == sql.ErrNoRows {
			return AccessHistory{}, ErrPolicyNotFound
		}
		if err != nil {
			return AccessHistory{}, errPolicyStorage
		}
	}
	events, err := queryListContext(s.ctx, s.query, func(rows *sql.Rows) (AccessEvent, error) {
		var e AccessEvent
		err := rows.Scan(&e.ID, &e.CompanyID, &e.PolicyVersionID, &e.Revision, &e.DecidedAt,
			&e.Source, &e.Action, &e.Outcome, &e.Reason, &e.TaskID, &e.RequestID, &e.TargetRef)
		return e, err
	}, `
SELECT h.id, h.company_id, h.policy_version_id, v.revision, h.decided_at,
       h.source, h.action, h.outcome, h.reason, COALESCE(h.task_id,0), COALESCE(h.request_id,0), COALESCE(h.target_ref,'')
FROM public.program_access_history h
JOIN public.company_policy_versions v ON v.company_id OPERATOR(pg_catalog.=) h.company_id
    AND v.id OPERATOR(pg_catalog.=) h.policy_version_id
WHERE h.company_id OPERATOR(pg_catalog.=) $1
  AND ($2::bigint OPERATOR(pg_catalog.=) 0 OR
       (h.decided_at, h.id) OPERATOR(pg_catalog.<) ($3, $2))
ORDER BY h.decided_at DESC, h.id DESC LIMIT $4`, companyID, before, cutoff, pageSize+1)
	if err != nil {
		return AccessHistory{}, errPolicyStorage
	}
	page := AccessHistory{Events: events}
	if len(events) > pageSize {
		page.Events = events[:pageSize]
		page.NextBefore = events[pageSize-1].ID
	}
	return page, nil
}
