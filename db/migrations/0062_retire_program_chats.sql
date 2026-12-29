-- Keep 0058 in the migration history. Remove the unused tables on fresh
-- installs, but never discard messages from an existing workspace.
DO $$
BEGIN
    LOCK TABLE public.program_chats, public.program_chat_turns IN ACCESS EXCLUSIVE MODE;
    IF NOT EXISTS (SELECT 1 FROM public.program_chats)
       AND NOT EXISTS (SELECT 1 FROM public.program_chat_turns) THEN
        DROP TABLE public.program_chat_turns, public.program_chats;
    END IF;
END;
$$;
