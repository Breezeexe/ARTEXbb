import { t } from "@/i18n";
import { ApiError, apiFetch } from "@/lib/api-fetch";
import { isPolicyText } from "@/lib/program-policy";
import { ownsDocumentRoute } from "@/lib/program-route";

export type DocumentSummary = { id: number; company_id: number; title: string; revision: number };
export type ProgramDocument = DocumentSummary & { markdown: string };
type DocumentInput = Pick<ProgramDocument, "title" | "markdown">;

const documentErrors: Record<number, string> = {
  400: t("Use a title of 1–255 characters and valid Markdown text."),
  401: t("Your local session has ended."),
  403: t("You do not have access to this document."),
  404: t("Document not found in this program."),
  409: t("The saved document has changed. Copy your edits before reopening it."),
  413: t("This document is too large to save."),
  502: t("The local service returned an unexpected document."),
  503: t("Document storage is unavailable. Try again."),
};

export function documentError(error: unknown): string {
  const reason = error instanceof ApiError ? documentErrors[error.status] : undefined;
  return reason ?? t("Could not complete the request. Check the local service and try again.");
}

function failure(status: number) {
  return new ApiError("Document request failed", status);
}

function validId(id: number) {
  return Number.isSafeInteger(id) && id > 0;
}

function summary(row: DocumentSummary | null, companyId: number): DocumentSummary {
  if (!row || row.company_id !== companyId || !validId(row.id) || !validId(row.revision) || !isPolicyText(row.title)) {
    throw failure(502);
  }
  return { id: row.id, company_id: companyId, title: row.title, revision: row.revision };
}

async function request(
  companyId: number,
  id: number | null,
  signal: AbortSignal,
  operation: "read" | "download" | DocumentInput = "read",
) {
  if (!validId(companyId) || (id !== null && !validId(id))) throw failure(400);
  if (process.env.NEXT_PUBLIC_MOCK === "1") throw failure(503);
  const base = `/programs/${companyId}/documents`;
  const path = id === null ? base : `${base}/${id}`;
  const options: RequestInit = { cache: "no-store", signal };
  if (typeof operation === "object") {
    options.method = id === null ? "POST" : "PUT";
    options.headers = { "Content-Type": "application/json" };
    options.body = JSON.stringify(operation);
  }
  const selection = id ?? (options.method === "POST" ? "new" : null);
  const current = () => !signal.aborted && ownsDocumentRoute(companyId, selection);
  if (!current()) throw new DOMException("Canceled", "AbortError");
  const response = await apiFetch(operation === "download" ? `${path}/download` : path, options, current);
  if (!current()) throw new DOMException("Canceled", "AbortError");
  if (!response.ok) throw failure(response.status);
  return response;
}

async function detail(response: Response, companyId: number, id?: number): Promise<ProgramDocument> {
  const doc: ProgramDocument = await response.json();
  const row = summary(doc, companyId);
  if ((id !== undefined && id !== row.id) || !isPolicyText(doc.markdown)) throw failure(502);
  return { ...row, markdown: doc.markdown };
}

async function save(
  companyId: number,
  id: number | null,
  input: DocumentInput,
  signal: AbortSignal,
  expected?: number,
) {
  const title = input.title.replace(/^\p{White_Space}+|\p{White_Space}+$/gu, "");
  const { markdown } = input;
  if (!title || [...title].length > 255 || /[\r\n]/.test(title) || !isPolicyText(title) || !isPolicyText(markdown)) {
    throw failure(400);
  }
  const body = { title, markdown, expected_revision: expected };
  const doc = await detail(await request(companyId, id, signal, body), companyId, id ?? undefined);
  if (doc.title !== title || doc.markdown !== markdown || doc.revision !== (expected ?? 0) + 1) throw failure(502);
  return doc;
}

export const documentApi = {
  async list(companyId: number, signal: AbortSignal): Promise<DocumentSummary[]> {
    const response = await request(companyId, null, signal);
    const rows = await response.json();
    if (!Array.isArray(rows)) throw failure(502);
    return rows.map((row) => summary(row, companyId));
  },

  async get(companyId: number, id: number, signal: AbortSignal) {
    return detail(await request(companyId, id, signal), companyId, id);
  },

  create(companyId: number, input: DocumentInput, signal: AbortSignal) {
    return save(companyId, null, input, signal);
  },

  update(companyId: number, id: number, input: DocumentInput & { expected_revision: number }, signal: AbortSignal) {
    return save(companyId, id, input, signal, input.expected_revision);
  },

  async download(companyId: number, id: number, signal: AbortSignal) {
    const response = await request(companyId, id, signal, "download");
    if (response.headers.get("Content-Type")?.split(";")[0] !== "text/markdown") throw failure(502);
    return response.blob();
  },
};
