package db

import (
	"context"
	"database/sql"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var (
	ErrReportNotFound = errors.New("program report not found")
	ErrReportConflict = errors.New("program report has changed")
)

type ReportMetadata struct {
	ID        int64  `json:"id"`
	CompanyID int64  `json:"company_id"`
	Revision  int64  `json:"revision"`
	Status    string `json:"status"`
}

type ProgramReport struct {
	ReportMetadata
	Markdown string `json:"markdown"`
}

// ReportStore is scoped to one program and the transaction holding the
// operator and live session locks. A report never takes its owner from a DTO.
type ReportStore struct {
	ctx       context.Context
	query     policyQueryer
	companyID int64
}

func (d *DB) WithReportOperator(ctx context.Context, userID int64, sessionID string, companyID int64, op func(*ReportStore) error) error {
	return d.WithPolicyOperator(ctx, userID, sessionID, func(s *PolicyStore) error {
		if err := s.LockCompany(companyID); err != nil {
			if errors.Is(err, ErrPolicyNotFound) {
				return ErrReportNotFound
			}
			return err
		}
		if err := op(&ReportStore{ctx: ctx, query: s.query, companyID: companyID}); err != nil {
			return err
		}
		// WithPolicyOperator holds the session lock against revocation, but
		// the clock can still pass its deadline while a report row is busy.
		var live bool
		if err := s.query.QueryRowContext(ctx, `
SELECT expires_at OPERATOR(pg_catalog.>) pg_catalog.clock_timestamp()
FROM public.user_sessions WHERE id OPERATOR(pg_catalog.=) $1`, sessionID).Scan(&live); err != nil {
			return errPolicyStorage
		}
		if !live {
			return ErrPolicySession // roll back before releasing the row
		}
		return nil
	})
}

const (
	reportColumns       = "id, company_id, revision, status"
	reportDetailColumns = reportColumns + ", markdown"
)

func (s *ReportStore) List() ([]ReportMetadata, error) {
	rows, err := s.query.QueryContext(s.ctx, "SELECT "+reportColumns+`
FROM public.program_reports WHERE company_id=$1 ORDER BY id DESC`, s.companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReportMetadata{}
	for rows.Next() {
		var row ReportMetadata
		if err := rows.Scan(&row.ID, &row.CompanyID, &row.Revision, &row.Status); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func scanProgramReport(row *sql.Row) (*ProgramReport, error) {
	var r ProgramReport
	err := row.Scan(&r.ID, &r.CompanyID, &r.Revision, &r.Status, &r.Markdown)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrReportNotFound
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

const selectReport = "SELECT " + reportDetailColumns + `
FROM public.program_reports WHERE company_id=$1 AND id=$2`

func (s *ReportStore) Get(id int64) (*ProgramReport, error) {
	return scanProgramReport(s.query.QueryRowContext(s.ctx, selectReport, s.companyID, id))
}

func (s *ReportStore) CreateDraft(markdown string, key *uuid.UUID) (*ProgramReport, error) {
	report, err := scanProgramReport(s.query.QueryRowContext(s.ctx, `
INSERT INTO public.program_reports (company_id, markdown, create_key) VALUES ($1, $2, $3)
ON CONFLICT (company_id, create_key) DO NOTHING
RETURNING `+reportDetailColumns, pgx.QueryExecModeDescribeExec, s.companyID, markdown, key))
	if !errors.Is(err, ErrReportNotFound) || key == nil {
		return report, err
	}

	// A second statement sees the winning transaction after the unique-key
	// wait. A retry may recover the original draft, never overwrite a later edit.
	report, err = scanProgramReport(s.query.QueryRowContext(s.ctx, "SELECT "+reportDetailColumns+`
FROM public.program_reports WHERE company_id=$1 AND create_key=$2 FOR SHARE`, s.companyID, key))
	if err != nil {
		return nil, err
	}
	if report.Revision != 1 || report.Status != "draft" || report.Markdown != markdown {
		return nil, ErrReportConflict
	}
	return report, nil
}

// Serialize saves and decisions on the same row. The revision identifies
// text, not readiness: marking ready does not invalidate an identical save.
func (s *ReportStore) lockRevision(id, expected int64) (*ProgramReport, error) {
	r, err := scanProgramReport(s.query.QueryRowContext(s.ctx, selectReport+" FOR UPDATE", s.companyID, id))
	if err != nil {
		return nil, err
	}
	if r.Revision != expected {
		return nil, ErrReportConflict
	}
	return r, nil
}

func (s *ReportStore) Save(id, expected int64, markdown string) (*ProgramReport, error) {
	r, err := s.lockRevision(id, expected)
	if err != nil || r.Markdown == markdown {
		return r, err
	}
	return scanProgramReport(s.query.QueryRowContext(s.ctx, `
UPDATE public.program_reports SET markdown=$3, revision=revision+1, status='draft'
WHERE company_id=$1 AND id=$2 RETURNING `+reportDetailColumns,
		pgx.QueryExecModeDescribeExec, s.companyID, id, markdown))
}

func (s *ReportStore) MarkReady(id, expected int64) (*ProgramReport, error) {
	r, err := s.lockRevision(id, expected)
	if err != nil {
		return nil, err
	}
	if r.Status != "draft" {
		return nil, ErrReportConflict
	}
	return scanProgramReport(s.query.QueryRowContext(s.ctx, `
UPDATE public.program_reports SET status='ready'
WHERE company_id=$1 AND id=$2 RETURNING `+reportDetailColumns, s.companyID, id))
}
