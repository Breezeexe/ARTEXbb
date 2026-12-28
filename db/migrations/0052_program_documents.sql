-- One stable identity per program document. A save advances the head and
-- appends the exact Markdown in the same operator transaction.
CREATE TABLE IF NOT EXISTS public.program_documents (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- Legacy company deletion does not hold a live document operator session.
    company_id BIGINT NOT NULL CONSTRAINT program_documents_owner_fk REFERENCES public.companies(id) ON DELETE RESTRICT,
    revision   BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0)
);
CREATE INDEX IF NOT EXISTS program_documents_owner ON public.program_documents(company_id, id);

CREATE TABLE IF NOT EXISTS public.program_document_revisions (
    document_id BIGINT NOT NULL REFERENCES public.program_documents(id) ON DELETE CASCADE,
    revision    BIGINT NOT NULL CHECK (revision > 0),
    title       TEXT NOT NULL CHECK (char_length(title) BETWEEN 1 AND 255),
    markdown    TEXT NOT NULL,
    saved_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (document_id, revision)
);
