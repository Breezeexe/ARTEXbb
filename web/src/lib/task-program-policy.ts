import type { PolicyMetadata, RuleItem } from "@/lib/program-policy";

export interface TaskProgramPolicy {
  company_id: number;
  policy_version_id: number;
  revision: number;
  status: string;
  current: boolean;
  content_sha256: string;
  source_document: string;
  source_url: string;
  scope: { kind: "exact_host" | "wildcard" | "cidr"; value: string }[];
  exclusions: { kind: "exact_host" | "wildcard" | "cidr"; value: string }[];
  restrictions: RuleItem[];
  enforcement: string;
}

export function currentApprovedRevision(versions: PolicyMetadata[]): number | undefined {
  const latest = versions.filter((v) => v.status !== "draft").sort((a, b) => b.revision - a.revision)[0];
  return latest?.status === "approved" ? latest.policy_version_id : undefined;
}

export function programTaskBinding(companyId: number | undefined, policyVersionId: number | undefined) {
  if (
    !companyId ||
    !policyVersionId ||
    !Number.isSafeInteger(companyId) ||
    !Number.isSafeInteger(policyVersionId) ||
    companyId < 1 ||
    policyVersionId < 1
  ) {
    throw new Error("Select one program and its approved rules revision");
  }
  return { companyId, policyVersionId, companyIds: [] as number[], targetGate: true };
}
