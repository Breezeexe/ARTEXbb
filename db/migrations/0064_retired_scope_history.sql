-- ADR-0003. This is audit data, never a source of approvals or a member
-- of the live task_scope key space. A later manual entry is independent.
CREATE TABLE IF NOT EXISTS retired_task_scope (
    task_id  BIGINT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    scope_id BIGINT NOT NULL,
    snapshot JSONB NOT NULL,
    PRIMARY KEY (task_id, scope_id)
);

-- Reuse the read-only error from 0050. A task's own deletion still cascades.
CREATE TRIGGER trg_retired_scope_update BEFORE UPDATE OR TRUNCATE ON retired_task_scope
    FOR EACH STATEMENT EXECUTE FUNCTION protect_retired_decision();
CREATE TRIGGER trg_retired_scope_delete BEFORE DELETE ON retired_task_scope
    FOR EACH ROW WHEN (pg_trigger_depth() = 0) EXECUTE FUNCTION protect_retired_decision();

-- 0050 protects UPDATE, but a writer could also insert an already settled
-- decision. Only restore can bring an old decision back: the archive must
-- belong to this task and predate neither the request nor its decision.
CREATE FUNCTION check_retired_decision_restore() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog AS $$
BEGIN
    IF NEW.status = 'pending' OR NOT EXISTS (
        SELECT 1 FROM public.task_archives a
        WHERE a.task_id = NEW.task_id::bigint AND a.state = 'restoring'
          AND NEW.created_at <= a.archived_at
          AND (NEW.decided_at IS NULL OR NEW.decided_at <= a.archived_at)
    ) THEN
        RAISE EXCEPTION 'retired approval decisions are read-only' USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER trg_retired_decision_insert BEFORE INSERT ON intercept_pending
    FOR EACH ROW WHEN (NEW.decided_by = 'turbo') EXECUTE FUNCTION check_retired_decision_restore();
