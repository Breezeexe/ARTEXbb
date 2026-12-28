import { ApiError, apiFetch, getToken } from "@/lib/api-fetch";
import { currentProgramRoute, ownsReportRoute } from "@/lib/program-route";

type ReportOwner = { company_id: number; id: number };

export interface ReportAttachment {
  id: number;
  company_id: number;
  report_id: number;
  filename: string;
  size: number;
}

const maxAttachmentSize = 32 * 1024 * 1024;
const failure = (status: number) => new ApiError("Report file request failed", status);
const isID = (value: unknown): value is number => typeof value === "number" && Number.isSafeInteger(value) && value > 0;

function attachment(data: unknown, owner: ReportOwner): ReportAttachment {
  if (!data || typeof data !== "object") throw failure(502);
  const { id, company_id, report_id, filename, size } = data as Record<string, unknown>;
  if (
    !isID(id) ||
    company_id !== owner.company_id ||
    report_id !== owner.id ||
    typeof filename !== "string" ||
    !filename ||
    filename === "." ||
    filename === ".." ||
    /[/\\]/.test(filename) ||
    [...filename].some((char) => char.charCodeAt(0) < 32 || char.charCodeAt(0) === 127) ||
    !isID(size) ||
    size > maxAttachmentSize
  ) {
    throw failure(502);
  }
  return { id, company_id, report_id, filename, size };
}

async function request<T>(
  owner: ReportOwner,
  suffix: string,
  signal: AbortSignal,
  read: (response: Response) => Promise<T>,
  init?: RequestInit,
): Promise<T> {
  const { company_id, id } = owner;
  if (!isID(company_id) || !isID(id)) throw failure(400);
  const routeId = currentProgramRoute()?.reportId;
  const current = () =>
    !signal.aborted && ownsReportRoute(company_id, routeId) && (routeId === undefined || routeId === id);
  const canceled = () => new DOMException("Report file request canceled", "AbortError");
  if (!current()) throw canceled();
  if (process.env.NEXT_PUBLIC_MOCK === "1") throw failure(503);
  const session = getToken();
  if (!session) throw failure(401);
  const response = await apiFetch(
    `/companies/${company_id}/reports/${id}/${suffix}`,
    { ...init, signal, cache: "no-store" },
    current,
  );
  if (!current() || session !== getToken()) throw canceled();
  if (!response.ok) throw failure(response.status);
  const data = await read(response);
  if (!current() || session !== getToken()) throw canceled();
  return data;
}

function readBlob(response: Response, contentType: string) {
  if (response.headers.get("Content-Type")?.split(";")[0] !== contentType) throw failure(502);
  return response.blob();
}

export const reportFilesApi = {
  downloadMarkdown(report: ReportOwner & { revision: number }, signal: AbortSignal) {
    return request(report, "download", signal, (response) => {
      if (response.headers.get("X-Report-Revision") !== String(report.revision)) throw failure(409);
      return readBlob(response, "text/markdown");
    });
  },

  async list(owner: ReportOwner, signal: AbortSignal) {
    const data: unknown = await request(owner, "attachments", signal, (response) => response.json());
    if (!Array.isArray(data)) throw failure(502);
    const rows = data.map((item) => attachment(item, owner));
    if (new Set(rows.map(({ id }) => id)).size !== rows.length) throw failure(502);
    return rows;
  },

  async attach(owner: ReportOwner, file: File, signal: AbortSignal) {
    if (!file.size) throw failure(400);
    if (file.size > maxAttachmentSize) throw failure(413);
    const body = new FormData();
    body.append("file", file);
    const data: unknown = await request(owner, "attachments", signal, (response) => response.json(), {
      method: "POST",
      body,
    });
    const result = attachment(data, owner);
    if (result.size !== file.size) throw failure(502);
    return result;
  },

  async downloadAttachment(owner: ReportOwner, file: ReportAttachment, signal: AbortSignal) {
    const { id, size } = attachment(file, owner);
    const blob = await request(owner, `attachments/${id}`, signal, (response) =>
      readBlob(response, "application/octet-stream"),
    );
    if (blob.size !== size) throw failure(502);
    return blob;
  },
};
