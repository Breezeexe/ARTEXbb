-- Install triggers and backfill in a single migration snapshot. Existing
-- writers acquire these tables in different orders: abort a busy upgrade
-- before changing anything rather than deadlocking an in-flight decision.
LOCK TABLE public.tasks, public.company_policy_versions, public.company_policy_decisions,
           public.intercept_pending, public.target_pins IN SHARE ROW EXCLUSIVE MODE NOWAIT;

-- Display-only history. Nothing that authorizes work reads this table.
-- The original approval note is free text and can contain private material.
CREATE TABLE public.program_access_history (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    company_id bigint NOT NULL,
    policy_version_id bigint NOT NULL,
    task_id bigint,
    request_id bigint,
    target_ref text CHECK (target_ref ~ '^[0-9a-f]{16}$'),
    decided_at timestamptz NOT NULL,
    source text NOT NULL CHECK (source IN ('operator','rule','model','system','target_gate','turbo','unknown')),
    action text NOT NULL CHECK (action IN ('policy','target','tool')),
    outcome text NOT NULL CHECK (outcome IN ('allowed','denied','revoked','timeout')),
    reason text NOT NULL CHECK (reason IN ('policy_approved','policy_revoked','operator_approved','operator_rejected',
        'operator_revoked','rule_match','model_review','pin_match','exempt','rule_blocked','resolve_failed',
        'too_many','gate_unavailable','gate_disabled','operator_stop','task_deleted','cancelled','timeout',
        'policy_inactive','scope_conflict','live_check_required','retired','unavailable',
        'rules_verified','scope_confirmed','rules_changed','program_ended','approval_error')),
    FOREIGN KEY (company_id, policy_version_id)
        REFERENCES public.company_policy_versions(company_id, id) ON DELETE RESTRICT
);
CREATE INDEX program_access_history_page ON public.program_access_history(company_id, decided_at DESC, id DESC);
CREATE TRIGGER immutable_program_access_history BEFORE UPDATE OR DELETE OR TRUNCATE
    ON public.program_access_history FOR EACH STATEMENT EXECUTE FUNCTION public.reject_company_policy_mutation();

-- Recognize only exact presets for the given action. The fallback describes
-- the recorded operator decision without copying any part of a custom note.
CREATE FUNCTION public.program_policy_audit_reason(status text, note text) RETURNS text
LANGUAGE sql IMMUTABLE SET search_path = pg_catalog AS $$
    SELECT CASE WHEN status = 'approved' THEN
        CASE note WHEN 'Rules verified against the source' THEN 'rules_verified'
                  WHEN 'Scope and exclusions confirmed' THEN 'scope_confirmed'
                  ELSE 'policy_approved' END
    ELSE
        CASE note WHEN 'Program rules changed' THEN 'rules_changed'
                  WHEN 'Program participation ended' THEN 'program_ended'
                  WHEN 'Approval issued in error' THEN 'approval_error'
                  ELSE 'policy_revoked' END
    END
$$;

-- Policy writers need no permission to insert arbitrary history. The trigger
-- only accepts the authoritative table and never takes a caller's search path.
CREATE FUNCTION public.audit_program_policy() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
BEGIN
    IF TG_RELID <> 'public.company_policy_decisions'::regclass THEN
        RAISE EXCEPTION 'invalid policy source';
    END IF;
    INSERT INTO public.program_access_history(company_id, policy_version_id, decided_at, source, action, outcome, reason)
    VALUES (NEW.company_id, NEW.policy_version_id, NEW.decided_at, 'operator', 'policy',
            CASE NEW.status WHEN 'approved' THEN 'allowed' ELSE 'revoked' END,
            public.program_policy_audit_reason(NEW.status, NEW.reason));
    RETURN NULL;
END $$;
REVOKE ALL ON FUNCTION public.audit_program_policy() FROM PUBLIC;
CREATE TRIGGER audit_program_policy AFTER INSERT ON public.company_policy_decisions
    FOR EACH ROW EXECUTE FUNCTION public.audit_program_policy();

INSERT INTO public.program_access_history(company_id, policy_version_id, decided_at, source, action, outcome, reason)
SELECT company_id, policy_version_id, decided_at, 'operator', 'policy',
       CASE status WHEN 'approved' THEN 'allowed' ELSE 'revoked' END,
       public.program_policy_audit_reason(status, reason)
FROM public.company_policy_decisions ORDER BY decided_at, policy_version_id, status;

-- These sources can be archived or removed. Snapshot only closed decisions
-- with one immutable task/policy binding; never infer ownership from scope
-- labels, a conversation, a name or the currently approved revision.
-- The text comparison ignores malformed and noncanonical legacy task IDs.
CREATE INDEX tasks_bound_access_id ON public.tasks ((id::text)) WHERE policy_version_id IS NOT NULL;
CREATE UNIQUE INDEX program_request_once ON public.program_access_history(task_id, request_id)
    WHERE outcome <> 'revoked';

-- A program-local pseudonym lets the operator correlate the same target
-- after request cleanup. Do not copy URLs, credentials or pinned addresses.
CREATE FUNCTION public.program_target_ref(owner_id bigint, host text, port text) RETURNS text
LANGUAGE sql STABLE STRICT SET search_path = pg_catalog AS $$
    SELECT left(encode(sha256(convert_to(jsonb_build_array(owner_id, host, port)::text, 'UTF8')), 'hex'), 16)
$$;

CREATE VIEW public.program_request_decisions AS
SELECT t.company_id, t.policy_version_id, t.id AS task_id, i.id AS request_id, i.decided_at,
       CASE WHEN i.decision_source = 'target' AND i.audit #> '{targets,1}' IS NULL THEN
           public.program_target_ref(t.company_id, NULLIF(i.audit #>> '{targets,0,host}', ''), i.audit #>> '{targets,0,port}')
       END AS target_ref,
       CASE WHEN i.decided_by = 'human' THEN 'operator'
            WHEN i.decided_by = 'system' AND i.decision_source = 'target' THEN 'target_gate'
            WHEN i.decided_by IN ('system','model','rule','turbo') THEN i.decided_by
            ELSE 'unknown' END AS source,
       CASE WHEN i.decision_source = 'target' OR i.target_key IS NOT NULL THEN 'target' ELSE 'tool' END AS action,
       CASE WHEN i.status = 'timeout' THEN
            CASE i.audit->>'effective_action' WHEN 'allow' THEN 'allowed' WHEN 'deny' THEN 'denied' ELSE 'timeout' END
            ELSE i.status END AS outcome,
       CASE WHEN i.status = 'timeout' THEN 'timeout'
            WHEN i.decided_by = 'human' THEN
                CASE WHEN i.status = 'allowed' THEN 'operator_approved' ELSE 'operator_rejected' END
            WHEN i.decided_by = 'turbo' THEN 'retired'
            WHEN i.decided_by = 'rule' THEN 'rule_match'
            WHEN i.decided_by = 'model' THEN 'model_review'
            WHEN i.decided_by = 'system' THEN
                CASE i.audit->>'decision_reason'
                    WHEN 'operator_stop' THEN 'operator_stop'
                    WHEN 'task deleted' THEN 'task_deleted'
                    WHEN 'work cancelled' THEN 'cancelled'
                    WHEN 'task has no current program authorization' THEN 'policy_inactive'
                    WHEN 'the target gate was switched off; nothing was pinned' THEN 'gate_disabled'
                    ELSE CASE WHEN i.decision_source = 'target' AND i.audit #>> '{targets,0,outcome}' IN
                              ('pin_match','exempt','rule_blocked','resolve_failed','too_many','gate_unavailable')
                         THEN i.audit #>> '{targets,0,outcome}' ELSE 'unavailable' END
                END
            ELSE 'unavailable' END AS reason
FROM public.intercept_pending i
JOIN public.tasks t ON t.id::text = i.task_id AND t.policy_version_id IS NOT NULL
WHERE i.conversation_id IS NULL AND i.status <> 'pending' AND i.decided_at IS NOT NULL;

CREATE FUNCTION public.audit_program_request() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
BEGIN
    IF TG_RELID <> 'public.intercept_pending'::regclass THEN
        RAISE EXCEPTION 'invalid request source';
    END IF;
    INSERT INTO public.program_access_history
        (company_id, policy_version_id, task_id, request_id, decided_at, target_ref, source, action, outcome, reason)
    SELECT * FROM public.program_request_decisions WHERE request_id = NEW.id
    ON CONFLICT DO NOTHING; -- an archive restore is not a new decision
    RETURN NULL;
END $$;
REVOKE ALL ON FUNCTION public.audit_program_request() FROM PUBLIC;
CREATE TRIGGER audit_program_request AFTER INSERT OR UPDATE OF status ON public.intercept_pending
    FOR EACH ROW WHEN (NEW.status <> 'pending' AND NEW.task_id IS NOT NULL)
    EXECUTE FUNCTION public.audit_program_request();

INSERT INTO public.program_access_history
    (company_id, policy_version_id, task_id, request_id, decided_at, target_ref, source, action, outcome, reason)
SELECT * FROM public.program_request_decisions ORDER BY decided_at, request_id;

-- A pin revocation is separate from the original decision. Its request ID
-- is only attributable if an approval was recorded for the very same task.
CREATE VIEW public.program_pin_revocations AS
SELECT p.id AS pin_id, t.company_id, t.policy_version_id, t.id AS task_id, h.request_id, p.revoked_at,
       public.program_target_ref(t.company_id, p.host, p.port::text) AS target_ref,
       CASE WHEN p.revoked_reason = 'operator' THEN 'operator' ELSE 'system' END AS source,
       CASE p.revoked_reason WHEN 'operator' THEN 'operator_revoked' WHEN 'task_deleted' THEN 'task_deleted'
            WHEN 'turbo_removed' THEN 'retired' ELSE 'unavailable' END AS reason
FROM public.target_pins p
JOIN public.tasks t ON t.id = p.task_id AND t.policy_version_id IS NOT NULL
LEFT JOIN public.program_access_history h ON h.task_id = t.id AND h.request_id = p.intercept_id
    AND h.company_id = t.company_id AND h.policy_version_id = t.policy_version_id
    AND h.action = 'target' AND h.outcome = 'allowed'
WHERE p.conversation_id IS NULL AND p.status = 'revoked' AND p.revoked_at IS NOT NULL;

CREATE FUNCTION public.audit_program_pin() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog AS $$
BEGIN
    IF TG_RELID <> 'public.target_pins'::regclass THEN
        RAISE EXCEPTION 'invalid revocation source';
    END IF;
    INSERT INTO public.program_access_history
        (company_id, policy_version_id, task_id, request_id, decided_at, target_ref, source, action, outcome, reason)
    SELECT company_id, policy_version_id, task_id, request_id, revoked_at, target_ref, source, 'target', 'revoked', reason
    FROM public.program_pin_revocations WHERE pin_id = NEW.id;
    RETURN NULL;
END $$;
REVOKE ALL ON FUNCTION public.audit_program_pin() FROM PUBLIC;
CREATE TRIGGER audit_program_pin AFTER UPDATE OF status ON public.target_pins
    FOR EACH ROW WHEN (OLD.status <> 'revoked' AND NEW.status = 'revoked' AND NEW.task_id IS NOT NULL)
    EXECUTE FUNCTION public.audit_program_pin();

INSERT INTO public.program_access_history
    (company_id, policy_version_id, task_id, request_id, decided_at, target_ref, source, action, outcome, reason)
SELECT company_id, policy_version_id, task_id, request_id, revoked_at, target_ref, source, 'target', 'revoked', reason
FROM public.program_pin_revocations ORDER BY revoked_at, pin_id;
