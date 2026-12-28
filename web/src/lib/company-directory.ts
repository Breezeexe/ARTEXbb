import { isCompanyScopeKind } from "@/lib/company-scope";
import type { Company } from "@/lib/types";

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isPositiveID(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value > 0;
}

function isNonnegativeCount(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0;
}

function isOptionalString(value: unknown): boolean {
  return value === undefined || typeof value === "string";
}

function isScopeRow(row: unknown, owner: number): boolean {
  return (
    isRecord(row) &&
    isPositiveID(row.id) &&
    row.company_id === owner &&
    isCompanyScopeKind(row.kind) &&
    typeof row.raw === "string" &&
    isOptionalString(row.domain) &&
    isOptionalString(row.net) &&
    isOptionalString(row.value) &&
    isOptionalString(row.reason)
  );
}

// Validate the frontend projection of db.CompanyWithScope as one unit. A
// partial or malformed directory cannot prove that any program is absent.
export function isCompanyDirectory(rows: unknown): rows is Company[] {
  if (!Array.isArray(rows)) return false;
  const ids = new Set<number>();
  for (const row of rows) {
    if (
      !isRecord(row) ||
      !isPositiveID(row.id) ||
      ids.has(row.id) ||
      typeof row.name !== "string" ||
      !isOptionalString(row.logo) ||
      !isNonnegativeCount(row.asset_count)
    )
      return false;
    const owner = row.id;
    // CompanyWithScope always serializes scope; GetScope returns [] when empty.
    if (!Array.isArray(row.scope) || !row.scope.every((item) => isScopeRow(item, owner))) return false;
    ids.add(owner);
  }
  return true;
}
