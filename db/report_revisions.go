package db

import (
	"database/sql"
	"errors"

	"github.com/Autumn-27/artex/internal/outputguard"
)

// ID identifies one archived text globally; Revision is its number within
// the report. Never resolve a selection by number alone.
type ReportRevisionSummary struct {
	ID        int64 `json:"id"`
	ReportID  int64 `json:"report_id"`
	CompanyID int64 `json:"company_id"`
	Revision  int64 `json:"revision"`
}

type ReportRevision struct {
	ReportRevisionSummary
	Markdown string `json:"markdown"`
	redacted bool
}

func (s *ReportStore) ListRevisions(reportID int64) ([]ReportRevisionSummary, error) {
	// A report without any prior texts returns [], not a missing report.
	rows, err := s.query.QueryContext(s.ctx, `
SELECT h.id, h.revision FROM public.program_reports r
LEFT JOIN public.program_report_revisions h ON h.report_id=r.id
WHERE r.company_id=$1 AND r.id=$2 ORDER BY h.revision DESC`, s.companyID, reportID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ReportRevisionSummary
	for rows.Next() {
		var id, revision sql.NullInt64
		if err := rows.Scan(&id, &revision); err != nil {
			return nil, err
		}
		if !id.Valid {
			return []ReportRevisionSummary{}, nil
		}
		out = append(out, ReportRevisionSummary{
			ID: id.Int64, ReportID: reportID, CompanyID: s.companyID, Revision: revision.Int64,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, ErrReportNotFound
	}
	return out, nil
}

func (s *ReportStore) GetRevision(reportID, revisionID int64) (*ReportRevision, error) {
	var row ReportRevision
	err := s.query.QueryRowContext(s.ctx, `
SELECT h.id, h.report_id, r.company_id, h.revision, h.markdown
FROM public.program_reports r JOIN public.program_report_revisions h ON h.report_id=r.id
WHERE r.company_id=$1 AND r.id=$2 AND h.id=$3`, s.companyID, reportID, revisionID).
		Scan(&row.ID, &row.ReportID, &row.CompanyID, &row.Revision, &row.Markdown)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrReportNotFound
	}
	if err != nil {
		return nil, err
	}
	text := outputguard.Redact(row.Markdown)
	row.redacted = text != row.Markdown
	row.Markdown = text
	return &row, nil
}

func (s *ReportStore) RestoreRevision(reportID, revisionID, expected int64) (*ProgramReport, error) {
	source, err := s.GetRevision(reportID, revisionID)
	if err != nil {
		return nil, err
	}
	if source.redacted {
		return nil, outputguard.ErrSensitive
	}
	// Use the same locked, byte-exact change check as a manual edit. Only
	// text is restored; neither readiness nor ownership comes from history.
	return s.Save(reportID, expected, source.Markdown)
}
