package db

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrProgramPolicyHistory = errors.New("program has immutable policy history")
	ErrProgramLinkedHistory = errors.New("program has protected historical references")
)

// DeleteProgram removes local content only in the live operator transaction.
// The legacy CompanyStore deliberately cannot remove protected documents.
func (d *DB) DeleteProgram(ctx context.Context, userID int64, sessionID string, companyID int64) error {
	return d.WithPolicyOperator(ctx, userID, sessionID, func(s *PolicyStore) error {
		// Match scope writers' lock order. FOR UPDATE also excludes new owner
		// references and waits for in-flight document/report writes (KEY SHARE).
		if _, err := s.query.ExecContext(ctx, "SELECT pg_catalog.pg_advisory_xact_lock($1)", companyScopeMutationLock); err != nil {
			return errPolicyStorage
		}
		var id int64
		err := s.query.QueryRowContext(ctx, `
SELECT id FROM public.companies WHERE id OPERATOR(pg_catalog.=) $1 FOR UPDATE`, companyID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrCompanyNotFound
		}
		if err != nil {
			return errPolicyStorage
		}

		// Check in a new snapshot after the lock wait. Even a draft is
		// append-only. A task owner is not a legacy scope label, and SET
		// NULL on a lesson would silently turn local knowledge into global.
		// Lock even unapproved labels before filtering: an in-place approval
		// need not change its FK and thus need not lock the parent again.
		var policy, linked bool
		if err := s.query.QueryRowContext(ctx, `
WITH labels AS MATERIALIZED (
    SELECT approved_by_operator FROM public.task_scope
    WHERE company_id OPERATOR(pg_catalog.=) $1 FOR UPDATE
)
SELECT EXISTS (SELECT FROM public.company_policy_versions WHERE company_id OPERATOR(pg_catalog.=) $1),
       EXISTS (SELECT FROM public.tasks WHERE company_id OPERATOR(pg_catalog.=) $1)
       OR EXISTS (SELECT FROM labels WHERE approved_by_operator)
       OR EXISTS (SELECT FROM public.task_scope_egress WHERE company_id OPERATOR(pg_catalog.=) $1)
       OR EXISTS (SELECT FROM public.rsi_lessons WHERE company_id OPERATOR(pg_catalog.=) $1)`, id).Scan(&policy, &linked); err != nil {
			return errPolicyStorage
		}
		if policy {
			return ErrProgramPolicyHistory
		}
		if linked {
			return ErrProgramLinkedHistory
		}

		// Documents restrict legacy deletes; their own revisions cascade.
		if _, err := s.query.ExecContext(ctx, `
DELETE FROM public.program_documents WHERE company_id OPERATOR(pg_catalog.=) $1`, id); err != nil {
			return programDeleteError(err)
		}
		// Reports (including bytes, revisions and templates) and any retained
		// pre-0062 chats/remembered turns cascade. Shared assets lose only
		// their attribution; never delete or reassign unrelated catalog rows.
		if err := s.query.QueryRowContext(ctx, `
DELETE FROM public.companies WHERE id OPERATOR(pg_catalog.=) $1 RETURNING id`, id).Scan(&id); err != nil {
			return programDeleteError(err)
		}
		return nil
	})
}

func programDeleteError(err error) error {
	var pgErr *pgconn.PgError
	// PostgreSQL 18 distinguishes RESTRICT from other FK violations.
	if errors.As(err, &pgErr) && (pgErr.Code == "23503" || pgErr.Code == "23001") {
		return ErrProgramLinkedHistory
	}
	return errPolicyStorage
}
