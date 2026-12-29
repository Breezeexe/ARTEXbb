"use client";

import {
  type FormEvent,
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";

import { ArrowUp, Plus } from "lucide-react";

import { Button } from "@/components/ui/button";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { ApiError, getToken } from "@/lib/api-fetch";
import { shouldSubmitOnKey, useChatSendMode } from "@/lib/chat-send-mode";
import { getLocalStorageValue, setLocalStorageValue } from "@/lib/local-storage.client";
import { updateQuery } from "@/lib/navigation";
import {
  type ChatSummary,
  type ProgramConversation,
  programChatApi,
  programChatChanges,
  programChatError,
  type SavedChatHead,
  validChatMessage,
} from "@/lib/program-chat";
import { useCompanyStore } from "@/stores/company/company-store";

type Selection = { id: number | null; version: number };
type Send = typeof programChatApi.send;
type ReadError = { message: string; retry: () => void };

const noSavedHead = () => undefined;

function onChatPage() {
  return (
    window.location.pathname.replace(/\/+$/, "") === "/chat" && !new URLSearchParams(window.location.search).has("c")
  );
}

// Only an unqualified Chat link may use the saved program selection.
function linkedOwner(search: string) {
  const ids = new URLSearchParams(search).getAll("company");
  if (!ids.length) return undefined;
  return ids.length === 1 && /^[1-9]\d*$/.test(ids[0]) && Number.isSafeInteger(Number(ids[0])) ? Number(ids[0]) : null;
}

function ownsView(companyId: number) {
  const owner = linkedOwner(window.location.search);
  return (
    onChatPage() && (owner === undefined || owner === companyId) && useCompanyStore.getState().companyId === companyId
  );
}

function currentVisit(companyId: number) {
  const token = getToken();
  return () => getToken() === token && ownsView(companyId);
}

function lastChatKey(companyId: number) {
  return `artex.program-chat.${companyId}.last-conversation`;
}

function Failure({ message, retry }: ReadError) {
  return (
    <div className="flex flex-wrap items-center gap-2">
      <p role="alert" className="text-destructive text-sm">
        {message}
      </p>
      <Button type="button" size="sm" variant="outline" onClick={retry}>
        {t("Reload")}
      </Button>
    </div>
  );
}

export function ProgramChat({ search }: { search: string }) {
  const owner = linkedOwner(search);
  const companyId = useCompanyStore((s) => s.companyId);
  const directory = useCompanyStore((s) => s.directory);
  const directoryFailure = useCompanyStore((s) => s.directoryFailure);
  const restoring = useCompanyStore((s) => s.restorePending);
  const setCompany = useCompanyStore((s) => s.setCompany);
  const [directoryReload, setDirectoryReload] = useState(0);
  const company = directory?.rows.find((row) => row.id === companyId && (owner === undefined || owner === companyId));
  const [busyOwners, setBusyOwners] = useState<ReadonlySet<number>>(new Set());
  const pendingOwners = useRef(new Set<number>());

  useLayoutEffect(() => {
    if (restoring || !directory || !onChatPage()) return;
    if (linkedOwner(window.location.search) !== owner) return;
    const active = useCompanyStore.getState().companyId;
    // Pin a restored program to this history entry before the first switch.
    if (owner === undefined && active !== null) {
      updateQuery({ company: String(active) }, "replace");
      return;
    }
    const selected = directory.rows.find((row) => row.id === owner);
    if (active !== (selected?.id ?? null)) {
      setCompany(selected?.id ?? null, selected?.name);
    }
    // Both the sidebar and the page picker change the same confirmed filter.
    // Keep an explicit link accurate on reload, even with other tabs open.
    return useCompanyStore.subscribe((next, prev) => {
      if (next.companyId === prev.companyId || !onChatPage() || linkedOwner(window.location.search) !== owner) return;
      updateQuery(
        { company: next.companyId?.toString() ?? null },
        next.directory === prev.directory ? "push" : "replace",
      );
    });
  }, [owner, directory, restoring, setCompany]);

  useEffect(() => {
    // MainContent normally restores the saved selection. If its directory
    // request failed, an explicit reload can retry that read from this page.
    if ((restoring && directoryReload === 0) || directory || !onChatPage()) return;
    return useCompanyStore.getState().loadDirectory(api.companies, onChatPage).cancel;
  }, [directory, directoryReload, restoring]);

  const send: Send = useCallback(async (owner, chatId, input, active) => {
    if (pendingOwners.current.has(owner)) throw new ApiError("Program chat is busy", 409);
    pendingOwners.current.add(owner);
    setBusyOwners(new Set(pendingOwners.current));
    try {
      return await programChatApi.send(owner, chatId, input, active);
    } finally {
      pendingOwners.current.delete(owner);
      setBusyOwners(new Set(pendingOwners.current));
    }
  }, []);

  return (
    <section className="flex min-w-0 flex-col gap-3 text-sm [overflow-wrap:anywhere]">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="font-semibold text-xl tracking-tight">{t("Chat")}</h1>
        {directory && (
          <NativeSelect
            aria-label={t("Switch program")}
            className="max-w-full"
            value={company?.id ?? ""}
            onChange={(event) => {
              const selected = directory.rows.find((row) => row.id === Number(event.currentTarget.value));
              setCompany(selected?.id ?? null, selected?.name);
            }}
          >
            <NativeSelectOption value="">{t("Select a program")}</NativeSelectOption>
            {directory.rows.map((row) => (
              <NativeSelectOption value={row.id} key={row.id}>
                {row.name} · #{row.id}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        )}
      </header>
      {!directory && directoryFailure && (
        <Failure message={t("Failed to load programs")} retry={() => setDirectoryReload((n) => n + 1)} />
      )}
      {!directory && !directoryFailure && <p role="status">{t("Loading…")}</p>}
      {directory && !company && <p>{t("Select a program to open its conversations.")}</p>}
      {company && (
        <ProgramConversationList
          key={company.id}
          companyId={company.id}
          busy={busyOwners.has(company.id)}
          send={send}
        />
      )}
    </section>
  );
}

function ProgramConversationList({ companyId, busy, send }: { companyId: number; busy: boolean; send: Send }) {
  const [rows, setRows] = useState<ChatSummary[] | null>(null);
  const [selected, setSelected] = useState<Selection | null>(null);
  const selectionVersion = useRef(0);
  const version = selected?.version;
  const isSelected = useCallback(() => selectionVersion.current === version, [version]);
  const [failure, setFailure] = useState("");
  const [reload, setReload] = useState(0);
  const snapshot = useCallback(() => programChatChanges.snapshot(companyId), [companyId]);
  const saved = useSyncExternalStore(programChatChanges.subscribe, snapshot, noSavedHead);

  useEffect(() => {
    void saved;
    void reload;
    const request = new AbortController();
    const visiting = currentVisit(companyId);
    const current = () => !request.signal.aborted && visiting();
    void programChatApi.list(companyId, request.signal, current).then(
      (result) => {
        if (!current()) return;
        setRows(result);
        setFailure("");
        const remembered = Number(getLocalStorageValue(lastChatKey(companyId)));
        setSelected(
          (previous) =>
            previous ?? { id: result.find((row) => row.id === remembered)?.id ?? result[0]?.id ?? null, version: 0 },
        );
      },
      (error: unknown) => {
        // apiFetch clears the token on the current session's 401. The page
        // layout owns that transition and removes the workspace.
        if (current()) setFailure(programChatError(error));
      },
    );
    return () => request.abort();
  }, [companyId, reload, saved]);

  function select(id: number | null) {
    if (id !== null && selected?.id === id) return;
    selectionVersion.current += 1;
    setSelected({ id, version: selectionVersion.current });
    if (id !== null) setLocalStorageValue(lastChatKey(companyId), String(id));
  }

  return (
    <div className="grid min-h-[50vh] overflow-hidden rounded-lg border sm:grid-cols-[minmax(10rem,16rem)_minmax(0,1fr)]">
      <aside
        className="flex min-w-0 flex-col gap-2 border-b bg-muted/25 p-3 sm:border-e sm:border-b-0"
        aria-label={t("Conversations")}
      >
        <Button type="button" variant="outline" disabled={!rows} onClick={() => select(null)}>
          <Plus /> {t("New conversation")}
        </Button>
        {failure && <Failure message={failure} retry={() => setReload((n) => n + 1)} />}
        {!rows && !failure && <p role="status">{t("Loading…")}</p>}
        {rows?.length === 0 && <p className="text-muted-foreground">{t("No conversations yet.")}</p>}
        {rows && rows.length > 0 && (
          <ul className="max-h-52 space-y-1 overflow-y-auto sm:max-h-[65vh]">
            {rows.map(({ id, title }) => (
              <li key={id}>
                <Button
                  type="button"
                  variant={selected?.id === id ? "secondary" : "ghost"}
                  className="h-auto w-full justify-start whitespace-normal text-start"
                  aria-current={selected?.id === id ? "true" : undefined}
                  onClick={() => select(id)}
                >
                  {title}
                </Button>
              </li>
            ))}
          </ul>
        )}
      </aside>
      {selected && (
        <Conversation
          key={selected.version}
          companyId={companyId}
          chatId={selected.id}
          busy={busy}
          savedHead={selected.id === saved?.id ? saved : undefined}
          send={send}
          onSelect={select}
          isSelected={isSelected}
        />
      )}
    </div>
  );
}

function Conversation({
  companyId,
  chatId,
  busy,
  savedHead,
  send,
  onSelect,
  isSelected,
}: {
  companyId: number;
  chatId: number | null;
  busy: boolean;
  savedHead?: SavedChatHead;
  send: Send;
  onSelect: (id: number) => void;
  isSelected: () => boolean;
}) {
  const [conversation, setConversation] = useState<ProgramConversation | null>(null);
  const [draft, setDraft] = useState("");
  const [remember, setRemember] = useState(false);
  const [loading, setLoading] = useState(chatId !== null);
  const [sending, setSending] = useState(false);
  const [reload, setReload] = useState(0);
  const [readError, setReadError] = useState("");
  const [writeError, setWriteError] = useState<{ error: unknown } | null>(null);
  const mounted = useRef(false);
  const history = useRef<HTMLDivElement>(null);
  const inputId = useId();
  const sendMode = useChatSendMode();

  useLayoutEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  useLayoutEffect(() => {
    void savedHead;
    void reload;
    if (chatId === null) return;
    const request = new AbortController();
    const visiting = currentVisit(companyId);
    const current = () => !request.signal.aborted && visiting() && isSelected();
    setLoading(true);
    setReadError("");
    void programChatApi.get(companyId, chatId, request.signal, current).then(
      (value) => {
        if (!current()) return;
        setConversation(value);
        setLoading(false);
      },
      (error: unknown) => {
        if (!current()) return;
        setConversation(null);
        setReadError(programChatError(error));
        setLoading(false);
      },
    );
    return () => request.abort();
  }, [chatId, companyId, isSelected, reload, savedHead]);

  useLayoutEffect(() => {
    if (conversation && history.current) history.current.scrollTop = history.current.scrollHeight;
  }, [conversation]);

  const valid = validChatMessage(draft);
  const disabled = busy || loading || (chatId !== null && !conversation) || !valid;

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (disabled) return;
    const visiting = currentVisit(companyId);
    const active = () => mounted.current && visiting() && isSelected();
    if (!active()) return;
    setWriteError(null);
    setSending(true);
    try {
      const result = await send(
        companyId,
        chatId,
        { message: draft, remember, expected_revision: conversation?.revision ?? 0 },
        active,
      );
      if (!active()) return;
      setDraft("");
      setRemember(false);
      if (chatId === null) onSelect(result.id);
    } catch (error) {
      if (active()) setWriteError({ error });
    } finally {
      if (active()) setSending(false);
    }
  }

  function refresh() {
    setWriteError(null);
    setReload((n) => n + 1);
  }

  return (
    <div className="flex min-w-0 flex-col">
      <section
        ref={history}
        className="flex max-h-[58vh] min-h-32 flex-1 flex-col gap-3 overflow-y-auto p-4"
        aria-label={t("Conversation history")}
      >
        {conversation && (
          <>
            <h2 className="font-medium">{conversation.title}</h2>
            <ol className="flex flex-col gap-3">
              {conversation.turns.map((turn, index) => (
                // The history is append-only; each ordinal identifies a stored turn.
                // biome-ignore lint/suspicious/noArrayIndexKey: ordinal is the stable identity
                <li key={index} className="flex flex-col gap-2">
                  <div className="ms-auto max-w-[90%] rounded-lg bg-muted px-3 py-2">
                    <p className="mb-1 font-medium text-muted-foreground text-xs">{t("You")}</p>
                    <p className="whitespace-pre-wrap">{turn.user}</p>
                    {turn.remember && (
                      <p className="mt-1 text-muted-foreground text-xs">{t("Remembered for this program")}</p>
                    )}
                  </div>
                  <div className="me-auto max-w-[90%] rounded-lg bg-muted/40 px-3 py-2">
                    <p className="mb-1 font-medium text-muted-foreground text-xs">{t("Assistant")}</p>
                    <p className="whitespace-pre-wrap">{turn.assistant}</p>
                  </div>
                </li>
              ))}
            </ol>
          </>
        )}
        {chatId === null && <p className="text-muted-foreground">{t("Start a conversation in this program.")}</p>}
        {loading && <p role="status">{t("Loading…")}</p>}
        {readError && <Failure message={readError} retry={refresh} />}
        {busy && (
          <p role="status" className="text-muted-foreground">
            {t("Waiting for a reply in this program…")}
          </p>
        )}
      </section>
      <form className="flex flex-col gap-2 border-t p-3" onSubmit={(event) => void submit(event)}>
        <label htmlFor={inputId} className="font-medium">
          {t("Message")}
        </label>
        <Textarea
          id={inputId}
          value={draft}
          disabled={sending}
          onChange={(event) => setDraft(event.currentTarget.value)}
          onKeyDown={(event) => {
            if (!shouldSubmitOnKey(event, sendMode)) return;
            event.preventDefault();
            if (!disabled) event.currentTarget.form?.requestSubmit();
          }}
        />
        <p className="text-muted-foreground text-xs">
          {t(
            "Keep credentials out of messages. New conversations use the most recent marked messages (up to 128 KiB).",
          )}
        </p>
        {draft && /\P{White_Space}/u.test(draft) && !valid && (
          <p role="alert" className="text-destructive">
            {t("Use a nonempty message of up to 16 KiB.")}
          </p>
        )}
        {writeError &&
          (writeError.error instanceof ApiError && writeError.error.status === 409 ? (
            <Failure message={programChatError(writeError.error)} retry={refresh} />
          ) : (
            <p role="alert" className="text-destructive">
              {programChatError(writeError.error)}
            </p>
          ))}
        <div className="flex flex-wrap items-center justify-between gap-2">
          <label className="flex items-center gap-2 text-muted-foreground">
            <input
              type="checkbox"
              checked={remember}
              disabled={sending}
              onChange={(event) => setRemember(event.currentTarget.checked)}
            />
            {t("Remember for this program")}
          </label>
          <Button type="submit" disabled={disabled}>
            <ArrowUp /> {t("Send")}
          </Button>
        </div>
      </form>
    </div>
  );
}
