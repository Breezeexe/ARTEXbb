-- Server-owned vetoes, never grants. Retain the identifiers even if a
-- source is deleted: losing a source must not turn a conversation into
-- an independent one. NULL means a pre-migration origin is unknown; only
-- a known independent conversation has an empty list.
ALTER TABLE public.conversations
    ADD COLUMN trigger_task_ids bigint[],
    ADD CONSTRAINT conversation_trigger_ids_valid CHECK (
        array_position(trigger_task_ids, NULL) IS NULL AND 0 < ALL(trigger_task_ids)
    );

-- Set the default separately so old history stays readable but cannot
-- authorize a turn or pending approval without verifiable provenance.
ALTER TABLE public.conversations ALTER COLUMN trigger_task_ids SET DEFAULT '{}';
