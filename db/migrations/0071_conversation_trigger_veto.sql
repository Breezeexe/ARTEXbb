-- Server-owned vetoes, never grants. Retain the identifiers even if a
-- source is deleted: losing a source must not turn a conversation into
-- an independent one. Do not infer sources for pre-existing history.
ALTER TABLE public.conversations
    ADD COLUMN trigger_task_ids bigint[] NOT NULL DEFAULT '{}',
    ADD CONSTRAINT conversation_trigger_ids_valid CHECK (
        array_position(trigger_task_ids, NULL) IS NULL AND 0 < ALL(trigger_task_ids)
    );
