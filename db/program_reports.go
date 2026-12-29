package db

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"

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
	Markdown        string          `json:"markdown"`
	PolicyVersionID *int64          `json:"policy_version_id"`
	Proposal        *ReportProposal `json:"proposal,omitempty"`
}

type ReportProposal struct {
	ID       string `json:"id"`
	Markdown string `json:"markdown"`
}

type ReportCatalogProgram struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type ReportCatalog struct {
	Programs []ReportCatalogProgram `json:"programs"`
	Reports  []ReportMetadata       `json:"reports"`
}

// ListReportCatalog reads the directory and report metadata in a single
// snapshot, including programs without reports. It does not expose a store
// that can edit reports across owners.
func (d *DB) ListReportCatalog(ctx context.Context, userID int64, sessionID string) (*ReportCatalog, error) {
	catalog := ReportCatalog{Programs: []ReportCatalogProgram{}, Reports: []ReportMetadata{}}
	err := d.withLiveReportSession(ctx, userID, sessionID, func(s *PolicyStore) error {
		rows, err := s.query.QueryContext(ctx, `
SELECT c.id, c.name, r.id, r.revision, r.status
FROM public.companies c
LEFT JOIN public.program_reports r ON r.company_id OPERATOR(pg_catalog.=) c.id
ORDER BY r.id DESC NULLS LAST, c.id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		seen := make(map[int64]bool)
		for rows.Next() {
			var owner ReportCatalogProgram
			var id, revision sql.NullInt64
			var status sql.NullString
			if err := rows.Scan(&owner.ID, &owner.Name, &id, &revision, &status); err != nil {
				return err
			}
			if !seen[owner.ID] {
				catalog.Programs = append(catalog.Programs, owner)
				seen[owner.ID] = true
			}
			if id.Valid {
				catalog.Reports = append(catalog.Reports, ReportMetadata{
					ID: id.Int64, CompanyID: owner.ID, Revision: revision.Int64, Status: status.String,
				})
			}
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(catalog.Programs, func(a, b ReportCatalogProgram) int { return cmp.Compare(a.ID, b.ID) })
	return &catalog, nil
}

// ReportStore is scoped to one program and the transaction holding the
// operator and live session locks. A report never takes its owner from a DTO.
type ReportStore struct {
	ctx       context.Context
	query     policyQueryer
	companyID int64
}

func (d *DB) WithReportOperator(ctx context.Context, userID int64, sessionID string, companyID int64, op func(*ReportStore) error) error {
	return d.withLiveReportSession(ctx, userID, sessionID, func(s *PolicyStore) error {
		if err := s.LockCompany(companyID); err != nil {
			if errors.Is(err, ErrPolicyNotFound) {
				return ErrReportNotFound
			}
			return err
		}
		return op(&ReportStore{ctx: ctx, query: s.query, companyID: companyID})
	})
}

func (d *DB) withLiveReportSession(ctx context.Context, userID int64, sessionID string, op func(*PolicyStore) error) error {
	return d.WithPolicyOperator(ctx, userID, sessionID, func(s *PolicyStore) error {
		if err := op(s); err != nil {
			return err
		}
		// WithPolicyOperator holds the session lock against revocation, but
		// the clock can still pass its deadline while a report query waits.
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
	reportDetailColumns = reportColumns + ", markdown, policy_version_id, proposal_id::text, proposal_markdown"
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
	var proposalID, proposalMarkdown sql.NullString
	err := row.Scan(&r.ID, &r.CompanyID, &r.Revision, &r.Status, &r.Markdown, &r.PolicyVersionID, &proposalID, &proposalMarkdown)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrReportNotFound
	}
	if err != nil {
		return nil, err
	}
	if proposalID.Valid {
		r.Proposal = &ReportProposal{ID: proposalID.String, Markdown: proposalMarkdown.String}
	}
	return &r, nil
}

const selectReport = "SELECT " + reportDetailColumns + `
FROM public.program_reports WHERE company_id=$1 AND id=$2`

func (s *ReportStore) Get(id int64) (*ProgramReport, error) {
	return scanProgramReport(s.query.QueryRowContext(s.ctx, selectReport, s.companyID, id))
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
	return s.replaceText(id, markdown, false)
}

// replaceText is used only when the text changes and the row is locked.
func (s *ReportStore) replaceText(id int64, markdown string, clearProposal bool) (*ProgramReport, error) {
	// A changed manual save with no pending proposal starts a new comparison.
	// Accepting a proposal keeps its fingerprint so a retry stays decided.
	return scanProgramReport(s.query.QueryRowContext(s.ctx, `
WITH archived AS (
    INSERT INTO public.program_report_revisions (report_id, revision, markdown)
    SELECT id, revision, markdown FROM public.program_reports WHERE company_id=$1 AND id=$2
)
UPDATE public.program_reports
SET markdown=$3, revision=revision+1, status='draft',
    proposal_id=CASE WHEN $4 THEN NULL ELSE proposal_id END,
    proposal_markdown=CASE WHEN $4 THEN NULL ELSE proposal_markdown END,
    last_proposal_hash=CASE WHEN proposal_id IS NULL THEN NULL ELSE last_proposal_hash END
WHERE company_id=$1 AND id=$2 RETURNING `+reportDetailColumns,
		pgx.QueryExecModeDescribeExec, s.companyID, id, markdown, clearProposal))
}

// Both the reviewed text and the selected proposal must still be current.
func (s *ReportStore) DecideProposal(id, expected int64, proposalID string, accept bool) (*ProgramReport, error) {
	r, err := s.lockRevision(id, expected)
	if err != nil {
		return nil, err
	}
	if r.Proposal == nil || r.Proposal.ID != proposalID {
		return nil, ErrReportConflict
	}
	if accept && r.Proposal.Markdown != r.Markdown {
		return s.replaceText(id, r.Proposal.Markdown, true)
	}
	return scanProgramReport(s.query.QueryRowContext(s.ctx, `
UPDATE public.program_reports SET proposal_id=NULL, proposal_markdown=NULL
WHERE company_id=$1 AND id=$2 RETURNING `+reportDetailColumns, s.companyID, id))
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
