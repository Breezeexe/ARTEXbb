import { t } from "@/i18n";
import { ApiError, apiFetch, getToken } from "@/lib/api-fetch";
import { SESSION_ENDED } from "@/lib/auth";
import { isPolicyText } from "@/lib/program-policy";

export type ChatSummary = {
  id: number;
  company_id: number;
  title: string;
  revision: number;
};

type ChatTurn = { user: string; assistant: string; remember: boolean };
export type ProgramConversation = ChatSummary & { turns: ChatTurn[] };
type NewTurn = { message: string; remember: boolean; expected_revision: number };
export type SavedChatHead = Pick<ChatSummary, "id" | "revision">;

// Survives client navigation away from Chat while a save is in flight. These
// are invalidation markers only: the current view rereads its own history.
const changedHeads = new Map<number, SavedChatHead>();
const subscribers = new Set<() => void>();

function notify() {
  for (const listener of subscribers) listener();
}

function clearChangedHeads() {
  changedHeads.clear();
  notify();
}

export const programChatChanges = {
  subscribe(listener: () => void) {
    window.addEventListener(SESSION_ENDED, clearChangedHeads);
    subscribers.add(listener);
    return () => {
      subscribers.delete(listener);
    };
  },
  snapshot: (companyId: number) => changedHeads.get(companyId),
};

const errors: Record<number, string> = {
  400: t("Use a nonempty message of up to 16 KiB."),
  401: t("Your local session has ended."),
  403: t("You do not have access to this program's conversations."),
  404: t("Conversation or program not found."),
  409: t("This conversation has changed. Reload it before sending again."),
  502: t("The local service did not return a valid response."),
  503: t("Chat is unavailable. Check the active AI profile or try again."),
};

export function programChatError(error: unknown) {
  return (
    (error instanceof ApiError ? errors[error.status] : undefined) ??
    t("Could not complete the request. Check the local service and try again.")
  );
}

export function validChatMessage(message: string) {
  return (
    isPolicyText(message) && /\P{White_Space}/u.test(message) && new TextEncoder().encode(message).byteLength <= 16_384
  );
}

function isID(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value > 0;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isText(value: unknown): value is string {
  return typeof value === "string" && isPolicyText(value) && /\P{White_Space}/u.test(value);
}

function failure(status: number) {
  return new ApiError("Program chat request failed", status);
}

function summary(value: unknown, companyId: number): ChatSummary {
  if (
    !isRecord(value) ||
    value.company_id !== companyId ||
    !isID(value.id) ||
    !isID(value.revision) ||
    !isText(value.title)
  ) {
    throw failure(502);
  }
  return { id: value.id, company_id: companyId, title: value.title, revision: value.revision };
}

function turn(value: unknown): ChatTurn {
  if (!isRecord(value) || !isText(value.user) || !isText(value.assistant) || typeof value.remember !== "boolean") {
    throw failure(502);
  }
  return { user: value.user, assistant: value.assistant, remember: value.remember };
}

function conversation(value: unknown, companyId: number, chatId: number | null): ProgramConversation {
  const head = summary(value, companyId);
  if (
    (chatId !== null && head.id !== chatId) ||
    !isRecord(value) ||
    !Array.isArray(value.turns) ||
    value.turns.length !== head.revision
  ) {
    throw failure(502);
  }
  return { ...head, turns: value.turns.map(turn) };
}

async function request(
  companyId: number,
  chatId: number | null,
  active: () => boolean,
  options: RequestInit,
): Promise<unknown> {
  if (!isID(companyId) || (chatId !== null && !isID(chatId))) throw failure(400);
  const token = getToken();
  const current = () => token === getToken() && !options.signal?.aborted && active();
  if (!current()) throw new DOMException("Canceled", "AbortError");
  const path = `/programs/${companyId}/chats${chatId === null ? "" : `/${chatId}`}`;
  const sending = options.method === "POST";
  // A submitted write outlives the initiating view, but not its session.
  // An unauthorized response for that same session still ends it.
  const response = await apiFetch(
    path,
    { cache: "no-store", ...options },
    sending ? () => token === getToken() : current,
  );
  if (!response.ok) throw failure(response.status);
  if (!sending && !current()) throw new DOMException("Canceled", "AbortError");
  return response.json();
}

export const programChatApi = {
  async list(companyId: number, signal: AbortSignal, active: () => boolean): Promise<ChatSummary[]> {
    const data = await request(companyId, null, active, { signal });
    if (!Array.isArray(data)) throw failure(502);
    const rows = data.map((value) => summary(value, companyId));
    if (new Set(rows.map(({ id }) => id)).size !== rows.length) throw failure(502);
    return rows;
  },

  async get(companyId: number, chatId: number, signal: AbortSignal, active: () => boolean) {
    return conversation(await request(companyId, chatId, active, { signal }), companyId, chatId);
  },

  async send(companyId: number, chatId: number | null, input: NewTurn, active: () => boolean) {
    if (
      !validChatMessage(input.message) ||
      (chatId === null ? input.expected_revision !== 0 : !isID(input.expected_revision))
    ) {
      throw failure(400);
    }
    const token = getToken();
    const data = await request(companyId, chatId, active, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(input),
    });
    const saved = conversation(data, companyId, chatId);
    const last = saved.turns.at(-1);
    if (
      saved.revision !== input.expected_revision + 1 ||
      last?.user !== input.message ||
      last.remember !== input.remember
    ) {
      throw failure(502);
    }
    if (getToken() === token) {
      changedHeads.set(companyId, { id: saved.id, revision: saved.revision });
      notify();
    }
    return saved;
  },
};
