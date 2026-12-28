import { updateQuery } from "@/lib/navigation";

type ProgramRoute = {
  companyId: number | null;
  policyId: number | null;
  documentId?: number | "new";
  reportId?: number;
};

function id(value: string) {
  return /^[1-9]\d*$/.test(value) && Number.isSafeInteger(Number(value)) ? Number(value) : null;
}

// A saved sidebar filter must never supply a missing owner for a deep link.
export function programRoute(search: string): ProgramRoute | null {
  const params = new URLSearchParams(search);
  const owners = params.getAll("company");
  const versions = params.getAll("policy");
  const documents = params.getAll("document");
  const reports = params.getAll("report");
  const companyId = id(owners[0] ?? "");
  const reportId = id(reports[0] ?? "");
  const policyId = id(versions[0] ?? "");
  const documentId = documents[0] === "new" ? "new" : id(documents[0] ?? "");
  if (
    owners.length > 1 ||
    versions.length > 1 ||
    documents.length > 1 ||
    reports.length > 1 ||
    (reports.length && (!companyId || !reportId || documents.length || versions.length)) ||
    (documents.length && (!companyId || !documentId || versions.length)) ||
    (owners.length && !companyId) ||
    (versions.length && (!companyId || !policyId))
  )
    return null;
  if (reportId) return { companyId, policyId, reportId };
  return documentId ? { companyId, policyId, documentId } : { companyId, policyId };
}

export function selectProgram(
  companyId: number | null,
  policyId: number | null = null,
  mode: "push" | "replace" = "push",
) {
  updateQuery(
    { company: companyId?.toString() ?? null, policy: policyId?.toString() ?? null, document: null, report: null },
    mode,
  );
}

export function selectDocument(companyId: number, documentId: number | "new" | null) {
  const created = typeof documentId === "number" && ownsDocumentRoute(companyId, "new");
  updateQuery(
    { company: String(companyId), policy: null, document: documentId?.toString() ?? null, report: null },
    created ? "replace" : "push",
  );
}

export function programsHref(companyId: number | null, policyId?: number) {
  if (!companyId || !Number.isSafeInteger(companyId) || companyId <= 0) return "/function/programs";
  const href = `/function/programs?company=${companyId}`;
  return policyId && Number.isSafeInteger(policyId) && policyId > 0 ? `${href}&policy=${policyId}` : href;
}

// Next may publish the destination URL before the old panel's cleanup runs.
export function onProgramsRoute() {
  return typeof window !== "undefined" && window.location.pathname?.replace(/\/+$/, "") === "/function/programs";
}

export function currentProgramRoute() {
  return onProgramsRoute() ? programRoute(window.location.search) : null;
}

export function ownsProgramRoute(companyId: number | null, policyId: number | null) {
  const route = currentProgramRoute();
  return (
    route?.companyId === companyId &&
    route.policyId === policyId &&
    route.documentId === undefined &&
    route.reportId === undefined
  );
}

export function ownsDocumentRoute(companyId: number, documentId: number | "new" | null) {
  const route = currentProgramRoute();
  return (
    route?.companyId === companyId &&
    route.policyId === null &&
    (route.documentId ?? null) === documentId &&
    route.reportId === undefined
  );
}

export function ownsReportRoute(companyId: number, reportId?: number) {
  const route = currentProgramRoute();
  return route?.companyId === companyId && route.reportId === reportId;
}
