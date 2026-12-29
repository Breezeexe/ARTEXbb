-- Operator notes are global: no program owner, revision table or import trigger.
CREATE TABLE public.knowledge_notes (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    title      TEXT NOT NULL CHECK (btrim(title) <> ''),
    tags       TEXT[] NOT NULL,
    content    TEXT NOT NULL,
    links      JSONB NOT NULL CHECK (jsonb_typeof(links) = 'array'),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
