-- Never infer an approval from legacy task_scope links or backfill old tasks.
ALTER TABLE public.tasks
    ADD COLUMN policy_version_id BIGINT,
    ADD CONSTRAINT task_policy_owner CHECK (policy_version_id IS NULL OR company_id IS NOT NULL),
    ADD CONSTRAINT task_policy_revision FOREIGN KEY (company_id, policy_version_id)
        REFERENCES public.company_policy_versions(company_id, id) ON DELETE RESTRICT;

-- Drafts do not displace a decision. Select the newest decided revision BEFORE
-- testing status: revocation must not reveal an older approval underneath it.
CREATE FUNCTION public.current_program_policy(owner_id BIGINT) RETURNS BIGINT
LANGUAGE sql STABLE SET search_path = pg_catalog AS $$
    SELECT CASE WHEN d.status = 'approved' AND v.content_sha256 = public.company_policy_digest(v) THEN v.id END
    FROM public.company_policy_versions v
    JOIN public.company_policy_decisions d ON d.company_id = v.company_id AND d.policy_version_id = v.id
    WHERE v.company_id = owner_id
    ORDER BY v.revision DESC, (d.status = 'revoked') DESC
    LIMIT 1
$$;

-- An approval is pinned at creation only. A later approval must not unlock an
-- existing queue, including one created while its proposed rules were a draft.
CREATE FUNCTION public.guard_task_policy_binding() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.policy_version_id IS NOT NULL AND
           NEW.policy_version_id IS DISTINCT FROM public.current_program_policy(NEW.company_id) THEN
            RAISE EXCEPTION 'task policy is not current' USING ERRCODE = '23514';
        END IF;
    ELSIF OLD.policy_version_id IS DISTINCT FROM NEW.policy_version_id OR
          (OLD.policy_version_id IS NOT NULL AND OLD.company_id IS DISTINCT FROM NEW.company_id) THEN
        RAISE EXCEPTION 'immutable task policy binding' USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER trg_task_policy_binding BEFORE INSERT OR UPDATE OF company_id, policy_version_id
    ON public.tasks FOR EACH ROW EXECUTE FUNCTION public.guard_task_policy_binding();
