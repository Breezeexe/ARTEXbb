package db

import (
	"database/sql"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

// The preview and the local snapshot use the same inert Markdown. There is
// no template language: only the literal marker for the agent's original text.
const (
	reportMarker      = "{{report}}"
	universalTemplate = "## Описание\n\n{{report}}\n\n## Результат\n\n## Приложения\n"
	platformTemplate  = "## Сводка\n\n{{report}}\n\n## Шаги для воспроизведения\n\n## Влияние\n\n## Дополнительные материалы\n"
)

type ReportTemplates struct {
	CompanyID int64  `json:"company_id"`
	Revision  int64  `json:"revision"`
	Selected  string `json:"selected"`
	Universal string `json:"universal"`
	Platform  string `json:"platform"`
	Custom    string `json:"custom"`
}

// Revision zero is the implicit default, not permission to overwrite a
// choice saved by another tab since the operator opened the preview.
func (s *ReportStore) SaveTemplates(expected int64, selected, custom string) (ReportTemplates, error) {
	if expected < 0 || !validPolicyText(custom) || strings.Count(custom, reportMarker) > 1 ||
		(selected != "universal" && selected != "platform" && selected != "custom") ||
		(selected == "custom" && strings.TrimSpace(custom) == "") {
		return ReportTemplates{}, ErrPolicyInvalid
	}
	var revision int64
	var err error
	if expected == 0 {
		err = s.query.QueryRowContext(s.ctx, `
INSERT INTO public.program_report_templates (company_id, selected, custom) VALUES ($1, $2, $3)
ON CONFLICT (company_id) DO NOTHING RETURNING revision`,
			pgx.QueryExecModeDescribeExec, s.companyID, selected, custom).Scan(&revision)
	} else {
		err = s.query.QueryRowContext(s.ctx, `
UPDATE public.program_report_templates SET selected=$2, custom=$3, revision=revision+1
WHERE company_id=$1 AND revision=$4 RETURNING revision`,
			pgx.QueryExecModeDescribeExec, s.companyID, selected, custom, expected).Scan(&revision)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ReportTemplates{}, ErrReportConflict
	}
	if err != nil {
		return ReportTemplates{}, err
	}
	return ReportTemplates{CompanyID: s.companyID, Revision: revision, Selected: selected,
		Custom: custom, Universal: universalTemplate, Platform: platformTemplate}, nil
}

func (s *ReportStore) Templates() (ReportTemplates, error) {
	out := ReportTemplates{CompanyID: s.companyID, Universal: universalTemplate, Platform: platformTemplate}
	err := s.query.QueryRowContext(s.ctx, `
SELECT revision, selected, custom FROM public.program_report_templates
WHERE company_id=$1`, s.companyID).Scan(&out.Revision, &out.Selected, &out.Custom)
	if errors.Is(err, sql.ErrNoRows) {
		out.Selected = "universal"
		return out, nil
	}
	return out, err
}
