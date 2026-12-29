-- Idempotent capture for ADR-0003. Open also runs this SQL inside 0050's
-- transaction, immediately before the destructive statements. At the normal
-- ledger position the old column is gone: never infer history from live data.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid = 'tasks'::regclass
               AND attname = 'turbo' AND NOT attisdropped) THEN
        -- The startup advisory lock does not exclude old application writers.
        -- Freeze both inputs until the same transaction finishes 0050.
        LOCK TABLE task_scope, task_scope_egress IN SHARE ROW EXCLUSIVE MODE;
        CREATE TABLE IF NOT EXISTS retired_task_scope (
            task_id  BIGINT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
            scope_id BIGINT NOT NULL,
            snapshot JSONB NOT NULL,
            PRIMARY KEY (task_id, scope_id)
        );
        -- A previous startup may have captured only the parent rows before
        -- failing to apply 0050. The originals still exist in this branch.
        ALTER TABLE retired_task_scope
            ADD COLUMN IF NOT EXISTS frozen_egress JSONB NOT NULL DEFAULT '[]';
        INSERT INTO retired_task_scope(task_id, scope_id, snapshot, frozen_egress)
        SELECT s.task_id, s.id, to_jsonb(s), COALESCE((
            SELECT jsonb_agg(e ORDER BY e.kind, e.value) FROM task_scope_egress e
            WHERE s.kind = 'company' AND e.task_id = s.task_id AND e.company_id = s.company_id
        ), '[]'::jsonb) FROM task_scope s
        WHERE source = 'turbo' OR (source = 'auto' AND approved_by_operator)
        ON CONFLICT (task_id, scope_id) DO UPDATE
        SET snapshot = EXCLUDED.snapshot, frozen_egress = EXCLUDED.frozen_egress;
    END IF;
END $$;
