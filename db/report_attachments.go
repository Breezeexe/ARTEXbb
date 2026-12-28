package db

import (
	"database/sql"
	"errors"

	"github.com/jackc/pgx/v5"
)

type ReportAttachment struct {
	ID        int64  `json:"id"`
	CompanyID int64  `json:"company_id"`
	ReportID  int64  `json:"report_id"`
	Filename  string `json:"filename"`
	Size      int    `json:"size"`
}

func (s *ReportStore) AddAttachment(reportID int64, filename string, data []byte) (ReportAttachment, error) {
	file := ReportAttachment{CompanyID: s.companyID, ReportID: reportID, Filename: filename, Size: len(data)}
	err := s.query.QueryRowContext(s.ctx, `
INSERT INTO public.program_report_attachments (report_id, filename, content)
SELECT id, $3, $4 FROM public.program_reports WHERE company_id=$1 AND id=$2
RETURNING id`, pgx.QueryExecModeDescribeExec, s.companyID, reportID, filename, data).Scan(&file.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return ReportAttachment{}, ErrReportNotFound
	}
	return file, err
}

// Keep the report in the result even when empty, so an unknown or foreign
// report is distinct from an empty list. Never load the file bytes here.
func (s *ReportStore) ListAttachments(reportID int64) ([]ReportAttachment, error) {
	rows, err := s.query.QueryContext(s.ctx, `
SELECT a.id, a.filename, octet_length(a.content)
FROM public.program_reports r
LEFT JOIN public.program_report_attachments a ON a.report_id=r.id
WHERE r.company_id=$1 AND r.id=$2 ORDER BY a.id`, s.companyID, reportID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var files []ReportAttachment
	for rows.Next() {
		var id, size sql.NullInt64
		var name sql.NullString
		if err := rows.Scan(&id, &name, &size); err != nil {
			return nil, err
		}
		if !id.Valid {
			return []ReportAttachment{}, nil
		}
		files = append(files, ReportAttachment{
			ID: id.Int64, CompanyID: s.companyID, ReportID: reportID, Filename: name.String, Size: int(size.Int64),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if files == nil {
		return nil, ErrReportNotFound
	}
	return files, nil
}

func (s *ReportStore) DownloadAttachment(reportID, attachmentID int64) (string, []byte, error) {
	var filename string
	var data []byte
	err := s.query.QueryRowContext(s.ctx, `
SELECT a.filename, a.content
FROM public.program_reports r
JOIN public.program_report_attachments a ON a.report_id=r.id
WHERE r.company_id=$1 AND r.id=$2 AND a.id=$3`, s.companyID, reportID, attachmentID).Scan(&filename, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, ErrReportNotFound
	}
	return filename, data, err
}
