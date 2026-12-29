-- Stop is terminal, not a resumable pause or a successful completion.
ALTER TABLE tasks DROP CONSTRAINT IF EXISTS tasks_status_check;
ALTER TABLE tasks ADD CONSTRAINT tasks_status_check
    CHECK (status IN ('created','running','paused','done','failed','timeout','stopped'));
-- Persist the barrier before trying the runner. A crash or lost response
-- during cleanup leaves an explicit, retryable state, never an implicit OK.
ALTER TABLE tasks ADD COLUMN stop_cleanup_pending BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE tasks ADD CONSTRAINT tasks_operator_stop_check
    CHECK (status <> 'stopped' OR (end_reason = 'operator_stop' AND completed_at IS NOT NULL AND NOT queued));
