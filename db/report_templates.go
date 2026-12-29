package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/internal/outputguard"
	"github.com/Autumn-27/artex/internal/reportmd"
	"github.com/google/uuid"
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
	if outputguard.Redact(custom) != custom {
		return ReportTemplates{}, outputguard.ErrSensitive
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
	return readReportTemplates(s.ctx, s.query, s.companyID)
}

func readReportTemplates(ctx context.Context, query policyQueryer, companyID int64) (ReportTemplates, error) {
	out := ReportTemplates{CompanyID: companyID, Universal: universalTemplate, Platform: platformTemplate}
	err := query.QueryRowContext(ctx, `
SELECT revision, selected, custom FROM public.program_report_templates
WHERE company_id=$1`, companyID).Scan(&out.Revision, &out.Selected, &out.Custom)
	if errors.Is(err, sql.ErrNoRows) {
		out.Selected = "universal"
		return out, nil
	}
	out.Custom = outputguard.Redact(out.Custom)
	return out, err
}

// Only an already-authored agent document with an explicit, unambiguous
// program owner can produce a local Draft. Never infer ownership from a
// legacy list, an asset, the operator's current view or the Markdown.
func snapshotAgentReport(ctx context.Context, tx *sql.Tx, sourceID int64, markdown string) error {
	if strings.TrimSpace(markdown) == "" {
		return nil
	}
	var companyID int64
	err := tx.QueryRowContext(ctx, `
SELECT t.company_id FROM public.findings f JOIN public.tasks t ON t.id=f.task_id
WHERE f.id=$1 AND t.company_id > 0 AND t.deleted_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM public.task_scope s WHERE s.task_id=t.id AND s.kind='company')
FOR SHARE OF t`, sourceID).Scan(&companyID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	templates, err := readReportTemplates(ctx, tx, companyID)
	if err != nil {
		return err
	}
	var layout string
	switch templates.Selected {
	case "universal":
		layout = templates.Universal
	case "platform":
		layout = templates.Platform
	case "custom":
		layout = templates.Custom
	default:
		return ErrPolicyInvalid
	}
	before, after, found := strings.Cut(layout, reportMarker)
	if !found {
		before += "\n\n"
	} else if after != "" {
		// In the standalone document EOF implicitly closes a code block;
		// in a template the following sections would still be inside it.
		if fence := reportmd.UnclosedFence(markdown); fence != "" {
			markdown += "\n" + fence
			if after[0] != '\n' && after[0] != '\r' {
				markdown += "\n"
			}
		}
	}
	// Scrub the assembled text too: a value and its label can arrive in
	// different inputs. The local report must not retain the raw credential.
	rendered := outputguard.Redact(before + markdown + after)
	// Archiving clears the optional FK. A stable creation key also protects
	// the operator's edited document after restoring the same source ID.
	key := uuid.NewSHA1(uuid.NameSpaceOID, []byte("artex:report:"+strconv.FormatInt(sourceID, 10)))
	fingerprint := sha256.Sum256([]byte(rendered))
	// Pin the rules in the same snapshot as the first insert. As in the
	// program overview, skip drafts and let revocation of the newest decided
	// revision leave a gap rather than reviving an earlier approval.
	_, err = tx.ExecContext(ctx, `
INSERT INTO public.program_reports AS r (company_id, source_finding_id, markdown, create_key, policy_version_id)
VALUES ($1, $2, $3, $4, (
    SELECT CASE WHEN d.status='approved' THEN v.id END
    FROM public.company_policy_versions v
    JOIN public.company_policy_decisions d ON d.company_id=v.company_id AND d.policy_version_id=v.id
    WHERE v.company_id=$1
    ORDER BY v.revision DESC, (d.status='revoked') DESC
    LIMIT 1
))
ON CONFLICT (company_id, create_key) DO UPDATE
SET proposal_id=pg_catalog.gen_random_uuid(), proposal_markdown=EXCLUDED.markdown, last_proposal_hash=$5
WHERE r.last_proposal_hash IS DISTINCT FROM $5`,
		pgx.QueryExecModeDescribeExec, companyID, sourceID, rendered, key, fingerprint[:])
	return err
}
