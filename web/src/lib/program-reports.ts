import { ApiError, apiFetch, getToken } from "@/lib/api-fetch";
import { currentProgramRoute, ownsReportRoute } from "@/lib/program-route";

export interface ReportSummary {
  id: number;
  company_id: number;
  status: "draft" | "ready";
  revision: number;
}

export interface ProgramReport extends ReportSummary {
  markdown: string;
}

export interface ReportCatalog {
  programs: Map<number, string>;
  reports: ReportSummary[];
}

export type ReportTemplateKind = "universal" | "platform" | "custom";

export type ReportTemplateSelection = { selected: ReportTemplateKind; custom: string };

export interface ReportTemplateSettings extends ReportTemplateSelection {
  company_id: number;
  revision: number;
  universal: string;
  platform: string;
}

export function isReportTemplateKind(value: unknown): value is ReportTemplateKind {
  return value === "universal" || value === "platform" || value === "custom";
}

const requestFailed = (status: number) => new ApiError("Program report request failed", status);
const isID = (value: unknown): value is number => typeof value === "number" && Number.isSafeInteger(value) && value > 0;
const isRecord = (value: unknown): value is Record<string, unknown> =>
  value !== null && typeof value === "object" && !Array.isArray(value);

function reportSummary(data: unknown, companyId: number, reportId?: number): ReportSummary {
  if (
    !isRecord(data) ||
    !isID(data.id) ||
    !isID(data.revision) ||
    data.company_id !== companyId ||
    (reportId !== undefined && data.id !== reportId) ||
    (data.status !== "draft" && data.status !== "ready")
  ) {
    throw requestFailed(500);
  }
  return { id: data.id, company_id: companyId, status: data.status, revision: data.revision };
}

function reportDetail(data: unknown, companyId: number, reportId?: number): ProgramReport {
  if (!isRecord(data) || typeof data.markdown !== "string") throw requestFailed(500);
  return { ...reportSummary(data, companyId, reportId), markdown: data.markdown };
}

function reportTemplateSettings(data: unknown, companyId: number): ReportTemplateSettings {
  if (
    !isRecord(data) ||
    data.company_id !== companyId ||
    typeof data.revision !== "number" ||
    !Number.isSafeInteger(data.revision) ||
    data.revision < 0 ||
    !isReportTemplateKind(data.selected) ||
    typeof data.universal !== "string" ||
    typeof data.platform !== "string" ||
    typeof data.custom !== "string"
  ) {
    throw requestFailed(500);
  }
  const { revision, selected, universal, platform, custom } = data;
  return { company_id: companyId, revision, selected, universal, platform, custom };
}

export function reportPath(companyId: number, reportId?: number) {
  if (!isID(companyId) || (reportId !== undefined && !isID(reportId))) throw requestFailed(400);
  const collection = `/companies/${companyId}/reports`;
  return reportId === undefined ? collection : `${collection}/${reportId}`;
}

function templatePath(companyId: number) {
  if (!isID(companyId)) throw requestFailed(400);
  return `/companies/${companyId}/report-templates`;
}

export async function requestReport<T>(
  companyId: number | "catalog",
  path: string,
  signal: AbortSignal,
  read: (response: Response) => Promise<T>,
  init?: RequestInit,
): Promise<T> {
  const reportId = currentProgramRoute()?.reportId;
  const isCurrent = () =>
    !signal.aborted &&
    (companyId === "catalog"
      ? typeof window !== "undefined" && window.location.pathname.replace(/\/+$/, "") === "/function/reports"
      : ownsReportRoute(companyId, reportId));
  const canceled = () => new DOMException("Report request canceled", "AbortError");
  if (!isCurrent()) throw canceled();
  if (process.env.NEXT_PUBLIC_MOCK === "1") throw requestFailed(503);
  const session = getToken();
  if (!session) throw requestFailed(401);
  const response = await apiFetch(path, { ...init, signal, cache: "no-store" }, isCurrent);
  if (!isCurrent() || session !== getToken()) throw canceled();
  if (!response.ok) throw requestFailed(response.status);
  const data = await read(response);
  if (!isCurrent() || session !== getToken()) throw canceled();
  return data;
}

function request(
  companyId: number | "catalog",
  path: string,
  signal: AbortSignal,
  method: "GET" | "POST" | "PUT" = "GET",
  body?: { markdown?: string; expected_revision: number } | (ReportTemplateSelection & { expected_revision: number }),
): Promise<unknown> {
  return requestReport(companyId, path, signal, (response) => response.json(), {
    method,
    ...(body && {
      body: JSON.stringify(body),
      headers: { "Content-Type": "application/json" },
    }),
  });
}

export const reportApi = {
  async catalog(signal: AbortSignal): Promise<ReportCatalog> {
    const data = await request("catalog", "/reports", signal);
    if (!isRecord(data) || !Array.isArray(data.programs) || !Array.isArray(data.reports)) throw requestFailed(500);
    const programs = new Map<number, string>();
    for (const program of data.programs) {
      if (!isRecord(program) || !isID(program.id) || programs.has(program.id) || typeof program.name !== "string") {
        throw requestFailed(500);
      }
      programs.set(program.id, program.name);
    }
    const reports = data.reports.map((row) => {
      if (!isRecord(row) || !isID(row.company_id) || !programs.has(row.company_id)) throw requestFailed(500);
      return reportSummary(row, row.company_id);
    });
    if (new Set(reports.map(({ id }) => id)).size !== reports.length) throw requestFailed(500);
    return { programs, reports };
  },

  async list(companyId: number, signal: AbortSignal) {
    const data = await request(companyId, reportPath(companyId), signal);
    if (!Array.isArray(data)) throw requestFailed(500);
    const rows = data.map((item) => reportSummary(item, companyId));
    if (new Set(rows.map(({ id }) => id)).size !== rows.length) throw requestFailed(500);
    return rows;
  },

  async get(companyId: number, reportId: number, signal: AbortSignal) {
    return reportDetail(await request(companyId, reportPath(companyId, reportId), signal), companyId, reportId);
  },

  async templates(companyId: number, signal: AbortSignal) {
    return reportTemplateSettings(await request(companyId, templatePath(companyId), signal), companyId);
  },

  async saveTemplates(settings: ReportTemplateSettings, selection: ReportTemplateSelection, signal: AbortSignal) {
    const { company_id, revision } = settings;
    const { selected, custom } = selection;
    const data = await request(company_id, templatePath(company_id), signal, "PUT", {
      expected_revision: revision,
      selected,
      custom,
    });
    const saved = reportTemplateSettings(data, company_id);
    if (saved.revision !== revision + 1 || saved.selected !== selected || saved.custom !== custom) {
      throw requestFailed(500);
    }
    return saved;
  },

  async save(report: ProgramReport, markdown: string, signal: AbortSignal) {
    const { company_id, id, revision } = report;
    const data = await request(company_id, reportPath(company_id, id), signal, "PUT", {
      markdown,
      expected_revision: revision,
    });
    const saved = reportDetail(data, company_id, id);
    const changed = report.markdown !== markdown;
    if (
      saved.markdown !== markdown ||
      (changed && saved.status !== "draft") ||
      (!changed && report.status === "ready" && saved.status !== "ready") ||
      saved.revision !== (changed ? revision + 1 : revision)
    ) {
      throw requestFailed(500);
    }
    return saved;
  },

  async markReady(report: ProgramReport, signal: AbortSignal) {
    const { company_id, id, revision } = report;
    const data = await request(company_id, `${reportPath(company_id, id)}/ready`, signal, "POST", {
      expected_revision: revision,
    });
    const ready = reportDetail(data, company_id, id);
    if (ready.status !== "ready" || ready.revision !== revision || ready.markdown !== report.markdown) {
      throw requestFailed(500);
    }
    return ready;
  },
};
