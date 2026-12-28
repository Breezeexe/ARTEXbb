-- Local documents, independent of the legacy publication stage on findings.
CREATE TABLE public.program_reports (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    company_id BIGINT NOT NULL REFERENCES public.companies(id) ON DELETE CASCADE,
    markdown   TEXT NOT NULL,
    revision   BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0),
    status     TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'ready'))
);
CREATE INDEX program_reports_by_company ON public.program_reports(company_id, id DESC);
