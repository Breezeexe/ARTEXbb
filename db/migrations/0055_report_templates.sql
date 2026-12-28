-- Built-in layouts live in the application. Only the operator's choice
-- and their program-specific Markdown are stored here.
CREATE TABLE public.program_report_templates (
    company_id BIGINT PRIMARY KEY REFERENCES public.companies(id) ON DELETE CASCADE,
    revision   BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0),
    selected   TEXT NOT NULL CHECK (selected IN ('universal', 'platform', 'custom')),
    custom     TEXT NOT NULL,
    CHECK (selected <> 'custom' OR custom <> '')
);

-- One local snapshot per agent document. Removing the source must not
-- remove the operator's edits or invalidate an existing report.
ALTER TABLE public.program_reports
    ADD COLUMN source_finding_id BIGINT UNIQUE REFERENCES public.findings(id) ON DELETE SET NULL;
