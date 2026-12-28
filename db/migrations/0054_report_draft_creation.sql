-- One creation intent per program, including a retry after a lost response.
-- Existing reports and clients without a creation key remain independent.
ALTER TABLE public.program_reports
    ADD COLUMN create_key UUID,
    ADD UNIQUE (company_id, create_key);
