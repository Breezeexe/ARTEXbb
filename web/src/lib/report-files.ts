import { ApiError } from "@/lib/api-fetch";
import { reportPath, requestReport } from "@/lib/program-reports";
import { currentProgramRoute } from "@/lib/program-route";

type ReportOwner = { company_id: number; id: number };

export interface ReportAttachment {
  id: number;
  company_id: number;
  report_id: number;
  filename: string;
  size: number;
}

export const reportFileLimitMiB = 32;
export const reportFileAccept = [
  ".jpg,.jpeg,.png,.gif,.webp,.avif,.bmp,.tif,.tiff,.heic,.heif,.svg,.ico,.jfif,.apng",
  ".mp4,.m4v,.webm,.mov,.avi,.mkv,.mpeg,.mpg,.ogv,.wmv,.3gp",
  ".txt,.md,.pdf,.csv,.log,.json,.doc,.docx,.odt,.xls,.xlsx,.ods,.ppt,.pptx,.rtf",
].join(",");
const maxAttachmentSize = reportFileLimitMiB * 1024 * 1024;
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
  const routeId = currentProgramRoute()?.reportId;
  if (routeId !== undefined && routeId !== id) throw new DOMException("Report changed", "AbortError");
  return requestReport(company_id, `${reportPath(company_id, id)}/${suffix}`, signal, read, init);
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
