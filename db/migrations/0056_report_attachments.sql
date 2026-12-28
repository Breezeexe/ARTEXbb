-- Bytes and metadata are committed together; the report is the sole owner.
CREATE TABLE public.program_report_attachments (
    id        BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    report_id BIGINT NOT NULL REFERENCES public.program_reports(id) ON DELETE CASCADE,
    filename  TEXT NOT NULL CHECK (filename <> ''),
    content   BYTEA NOT NULL CHECK (octet_length(content) > 0)
);
CREATE INDEX program_report_attachments_by_report
    ON public.program_report_attachments(report_id, id);
