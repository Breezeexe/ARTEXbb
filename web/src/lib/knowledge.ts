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

export { detail as parseKnowledgeNote, request as knowledgeRequest };

async function request(path: string, signal: AbortSignal, method = "GET", data?: object) {
  const session = getToken();
  if (!session) throw new ApiError("Unauthorized", 401);
  const current = () => !signal.aborted && getToken() === session;
  const response = await apiFetch(
    path,
    {
      method,
      signal,
      cache: "no-store",
      ...(data && { headers: { "Content-Type": "application/json" }, body: JSON.stringify(data) }),
    },
    current,
  );
  if (!response.ok) throw new ApiError("Note request failed", response.status);
  const result = response.status === 204 ? null : await response.json();
  if (!current()) throw new DOMException("Canceled", "AbortError");
  return result;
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
};
