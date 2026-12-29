-- Pending suggestions are not notes or a history of accepted text. Deleting
-- a note must never turn an outstanding edit into a new-note proposal.
CREATE TABLE public.knowledge_proposals (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    note_id         BIGINT REFERENCES public.knowledge_notes(id) ON DELETE CASCADE,
    base_updated_at TIMESTAMPTZ,
    proposed        JSONB NOT NULL CHECK (jsonb_typeof(proposed) = 'object'),
    CHECK ((note_id IS NULL) = (base_updated_at IS NULL))
);
CREATE INDEX knowledge_proposals_note_id ON public.knowledge_proposals (note_id);
