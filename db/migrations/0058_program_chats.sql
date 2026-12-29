-- Local text chats have no task, bridge or global conversation identity.
CREATE TABLE public.program_chats (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    company_id BIGINT NOT NULL REFERENCES public.companies(id) ON DELETE CASCADE,
    title      TEXT NOT NULL CHECK (title <> ''),
    revision   BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX program_chats_by_company ON public.program_chats(company_id, updated_at DESC, id DESC);

-- A turn becomes visible atomically, only after the provider has replied.
CREATE TABLE public.program_chat_turns (
    chat_id        BIGINT NOT NULL REFERENCES public.program_chats(id) ON DELETE CASCADE,
    revision       BIGINT NOT NULL CHECK (revision > 0),
    user_text      TEXT NOT NULL CHECK (user_text <> ''),
    assistant_text TEXT NOT NULL CHECK (assistant_text <> ''),
    remember       BOOLEAN NOT NULL DEFAULT FALSE,
    saved_at       TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (chat_id, revision)
);
CREATE INDEX program_chat_memory ON public.program_chat_turns(chat_id, saved_at DESC) WHERE remember;
