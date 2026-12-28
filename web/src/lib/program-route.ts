import { updateQuery } from "@/lib/navigation";

type ProgramRoute = { companyId: number | null; policyId: number | null };

function id(value: string) {
  return /^[1-9]\d*$/.test(value) && Number.isSafeInteger(Number(value)) ? Number(value) : null;
}

// A saved sidebar filter must never supply a missing owner for a deep link.
export function programRoute(search: string): ProgramRoute | null {
  const params = new URLSearchParams(search);
  const owners = params.getAll("company");
  const versions = params.getAll("policy");
  const companyId = id(owners[0] ?? "");
  const policyId = id(versions[0] ?? "");
  if (
    owners.length > 1 ||
    versions.length > 1 ||
    (owners.length && !companyId) ||
    (versions.length && (!companyId || !policyId))
  )
    return null;
  return { companyId, policyId };
}

export function selectProgram(
  companyId: number | null,
  policyId: number | null = null,
  mode: "push" | "replace" = "push",
) {
  updateQuery({ company: companyId?.toString() ?? null, policy: policyId?.toString() ?? null }, mode);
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
  return route?.companyId === companyId && route.policyId === policyId;
}
