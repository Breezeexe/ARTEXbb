-- The latest delivered edit is separate from the report text and readiness.
-- Only its fingerprint survives a decision, to ignore retries of that delivery.
ALTER TABLE public.program_reports
    ADD COLUMN proposal_id UUID,
    ADD COLUMN proposal_markdown TEXT,
    ADD COLUMN last_proposal_hash BYTEA,
    ADD CHECK ((proposal_id IS NULL) = (proposal_markdown IS NULL)),
    ADD CHECK (last_proposal_hash IS NULL OR octet_length(last_proposal_hash) = 32),
    ADD CHECK (proposal_id IS NULL OR last_proposal_hash IS NOT NULL);
