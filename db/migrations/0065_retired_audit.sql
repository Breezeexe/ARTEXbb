-- Company scope was a frozen set, not a reference to today's inventory.
ALTER TABLE retired_task_scope
    ADD COLUMN IF NOT EXISTS frozen_egress JSONB NOT NULL DEFAULT '[]';

-- A restoring archive is visible to other writers. Bind each normalized
-- record to its restore transaction, in an owner-controlled relation rather
-- than a session-provided temporary table. Nothing survives a restore: the
-- trigger consumes each row once, or the whole transaction rolls back.
CREATE UNLOGGED TABLE retired_restore_rows (
    restore_xid xid8 NOT NULL DEFAULT pg_current_xact_id(),
    id bigint NOT NULL,
    snapshot jsonb NOT NULL,
    PRIMARY KEY (restore_xid, id)
);
REVOKE ALL ON retired_restore_rows FROM PUBLIC;

-- Keep 0064's separate ownership, status and timestamp checks.
CREATE FUNCTION require_retired_snapshot() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog AS $$
BEGIN
    DELETE FROM public.retired_restore_rows r
        WHERE r.restore_xid = pg_current_xact_id()
          AND r.id = NEW.id AND r.snapshot = to_jsonb(NEW);
    IF FOUND THEN
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'retired approval is not in this restore' USING ERRCODE = '23514';
END $$;
CREATE TRIGGER trg_retired_snapshot BEFORE INSERT ON intercept_pending
    FOR EACH ROW WHEN (NEW.decided_by = 'turbo') EXECUTE FUNCTION require_retired_snapshot();
