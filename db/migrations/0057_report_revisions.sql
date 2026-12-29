-- The current text stays on the report. Archive it only when displaced,
-- including the first edit of a report created before this migration.
CREATE TABLE public.program_report_revisions (
    id        BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    report_id BIGINT NOT NULL REFERENCES public.program_reports(id) ON DELETE CASCADE,
    revision  BIGINT NOT NULL CHECK (revision > 0),
    markdown  TEXT NOT NULL,
    UNIQUE (report_id, revision)
);
