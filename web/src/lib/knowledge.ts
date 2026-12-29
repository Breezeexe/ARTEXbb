import { ApiError, apiFetch, getToken } from "@/lib/api-fetch";

export interface KnowledgeInput {
  title: string;
  tags: string[];
  content: string;
  links: { url: string; description: string }[];
}

export interface KnowledgeNote extends KnowledgeInput {
  id: number;
  updated_at: string;
}

type NoteSummary = Pick<KnowledgeNote, "id" | "title" | "tags">;
export interface KnowledgeCatalog {
  notes: NoteSummary[];
  tags: string[];
}

const collection = "/knowledge";
const invalidResponse = () => new ApiError("Invalid knowledge response", 500);
const strings = (value: unknown): value is string[] =>
  Array.isArray(value) && value.every((item) => typeof item === "string");

export class KnowledgeTransferError extends ApiError {
  constructor(
    status: number,
    readonly note?: number,
  ) {
    super("Knowledge transfer failed", status);
  }
}

function hasFields(value: unknown, ...fields: string[]): value is Record<string, unknown> {
  return (
    value !== null &&
    typeof value === "object" &&
    Object.keys(value).length === fields.length &&
    fields.every((field) => Object.hasOwn(value, field))
  );
}

function isExport(value: unknown) {
  return (
    hasFields(value, "version", "notes") &&
    value.version === 1 &&
    Array.isArray(value.notes) &&
    value.notes.every(
      (note) =>
        hasFields(note, "title", "tags", "content", "links") &&
        typeof note.title === "string" &&
        strings(note.tags) &&
        typeof note.content === "string" &&
        Array.isArray(note.links) &&
        note.links.every(
          (link) =>
            hasFields(link, "url", "description") &&
            typeof link.url === "string" &&
            typeof link.description === "string",
        ),
    )
  );
}

function isSummary(note: NoteSummary) {
  return Number.isSafeInteger(note?.id) && note.id > 0 && typeof note.title === "string" && strings(note.tags);
}

export function isKnowledgeInput(note: KnowledgeInput | null | undefined) {
  return (
    typeof note?.title === "string" &&
    strings(note.tags) &&
    typeof note.content === "string" &&
    Array.isArray(note.links) &&
    note.links.every((link) => typeof link?.url === "string" && typeof link.description === "string")
  );
}

function detail(note: KnowledgeNote, id?: number): KnowledgeNote {
  if (
    !isKnowledgeInput(note) ||
    !Number.isSafeInteger(note.id) ||
    note.id <= 0 ||
    (id !== undefined && note.id !== id) ||
    typeof note.updated_at !== "string" ||
    !note.updated_at
  ) {
    throw invalidResponse();
  }
  return note;
}

async function fetchKnowledge<T>(
  path: string,
  signal: AbortSignal,
  read: (response: Response) => Promise<T>,
  init?: RequestInit,
): Promise<T> {
  const session = getToken();
  if (!session) throw new ApiError("Unauthorized", 401);
  const current = () => !signal.aborted && getToken() === session;
  const checkCurrent = () => {
    if (!current()) throw new DOMException("Canceled", "AbortError");
  };
  const response = await apiFetch(path, { ...init, signal, cache: "no-store" }, current);
  checkCurrent();
  const result = await read(response).catch((error) => {
    checkCurrent();
    throw error;
  });
  checkCurrent();
  return result;
}

export { detail as parseKnowledgeNote, request as knowledgeRequest };

function request(path: string, signal: AbortSignal, method = "GET", data?: object) {
  return fetchKnowledge(
    path,
    signal,
    async (response) => {
      if (!response.ok) throw new ApiError("Note request failed", response.status);
      return response.status === 204 ? null : await response.json();
    },
    {
      method,
      ...(data && { headers: { "Content-Type": "application/json" }, body: JSON.stringify(data) }),
    },
  );
}

async function checkTransfer(response: Response) {
  if (response.ok) return;
  const payload = [400, 413, 422].includes(response.status) ? await response.json().catch(() => null) : null;
  const note = payload?.note;
  throw new KnowledgeTransferError(response.status, Number.isSafeInteger(note) && note > 0 ? note : undefined);
}

export const knowledgeApi = {
  async list(q: string, tag: string, signal: AbortSignal): Promise<KnowledgeCatalog> {
    const params = new URLSearchParams();
    if (q) params.set("q", q);
    if (tag) params.set("tag", tag);
    const data = await request(params.size ? `${collection}?${params}` : collection, signal);
    if (!Array.isArray(data?.notes) || !data.notes.every(isSummary) || !strings(data.tags)) throw invalidResponse();
    return data;
  },
  async get(id: number, signal: AbortSignal) {
    return detail(await request(`${collection}/${id}`, signal), id);
  },
  async create(input: KnowledgeInput, signal: AbortSignal) {
    return detail(await request(collection, signal, "POST", input));
  },
  async update(note: KnowledgeNote, input: KnowledgeInput, signal: AbortSignal) {
    const body = { ...input, expected_updated_at: note.updated_at };
    return detail(await request(`${collection}/${note.id}`, signal, "PUT", body), note.id);
  },
  async remove(note: KnowledgeNote, signal: AbortSignal) {
    await request(`${collection}/${note.id}`, signal, "DELETE", { expected_updated_at: note.updated_at });
  },
  async exportNotes(signal: AbortSignal) {
    return fetchKnowledge(
      `${collection}/export`,
      signal,
      async (response) => {
        await checkTransfer(response);
        const blob = await response.blob();
        if (blob.type !== "application/json" || !isExport(JSON.parse(await blob.text()))) throw invalidResponse();
        return blob;
      },
      { method: "GET" },
    );
  },
  async importNotes(file: File, signal: AbortSignal) {
    return fetchKnowledge(
      `${collection}/import`,
      signal,
      async (response) => {
        await checkTransfer(response);
        const data = await response.json();
        if (!Number.isSafeInteger(data?.imported) || data.imported < 0) throw invalidResponse();
        return data.imported as number;
      },
      { method: "POST", headers: { "Content-Type": "application/json" }, body: file },
    );
  },
};
