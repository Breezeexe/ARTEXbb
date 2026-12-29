-- Existing reports have no reliable creation-time policy. Leave them unlinked.
ALTER TABLE public.program_reports
    ADD COLUMN policy_version_id BIGINT,
    ADD FOREIGN KEY (company_id, policy_version_id)
        REFERENCES public.company_policy_versions (company_id, id) ON DELETE RESTRICT;
