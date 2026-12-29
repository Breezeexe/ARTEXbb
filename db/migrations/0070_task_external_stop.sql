-- Follow-ups and browser sessions may outlive the primary run. Fence
-- external actions without overwriting an already recorded task outcome.
ALTER TABLE tasks ADD COLUMN external_stop BOOLEAN NOT NULL DEFAULT false;
UPDATE tasks SET external_stop=true WHERE status='stopped';
ALTER TABLE tasks ADD CONSTRAINT tasks_external_stop_check CHECK (
    (NOT external_stop OR status IN ('done','failed','timeout','stopped'))
    AND (status <> 'stopped' OR external_stop)
    AND (NOT stop_cleanup_pending OR external_stop)
);
