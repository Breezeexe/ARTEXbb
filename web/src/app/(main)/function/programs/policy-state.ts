import { t } from "@/i18n";
import { type PolicyDetail, type PolicyMetadata, parsePolicyObjectFields, policyApi } from "@/lib/program-policy";

export type PolicySnapshot = { versions: PolicyMetadata[]; policy: PolicyDetail | null };

// The mounted Programs page owns the floor across History/Detail changes.
// Only decoded metadata enters it, never a document or an in-flight request.
export function policySession() {
  const floors = new Map<string, PolicyMetadata>();
  return {
    floor(companyId: number, policyId: number | null) {
      return floors.get(`${companyId}:${policyId}`);
    },
    history(versions: PolicyMetadata[]) {
      // List alone can neither advance a floor nor roll it back. Only
      // substitute known metadata for an exact earlier audit prefix.
      const rows = [];
      for (const row of versions) {
        const known = floors.get(`${row.company_id}:${row.policy_version_id}`);
        if (!known || extendsVersion(known, row)) rows.push(row);
        else if (extendsVersion(row, known)) rows.push(known);
        else return null;
      }
      return rows;
    },
    accept(row: PolicyMetadata) {
      if ("source_document" in row || "normalized_policy" in row || "ambiguities" in row) return false;
      const key = `${row.company_id}:${row.policy_version_id}`;
      const previous = floors.get(key);
      if (previous && !extendsVersion(previous, row)) return false;
      if (!previous || previous.status !== row.status) floors.set(key, row);
      return true;
    },
  };
}

// The API decoder enforces exactly 0/1/2 ordered decisions for
// draft/approved/revoked. A legal successor preserves the entire prefix,
// not just its length. This also pins the immutable part of the version.
export function extendsVersion(previous: PolicyMetadata, next: PolicyMetadata) {
  return (
    previous.company_id === next.company_id &&
    previous.policy_version_id === next.policy_version_id &&
    previous.revision === next.revision &&
    previous.version_label === next.version_label &&
    previous.source_type === next.source_type &&
    previous.source_url === next.source_url &&
    previous.created_by === next.created_by &&
    previous.created_at === next.created_at &&
    previous.content_sha256 === next.content_sha256 &&
    previous.decisions.every((decision, index) => {
      const current = next.decisions[index];
      return (
        decision.status === current?.status &&
        decision.actor_id === current.actor_id &&
        decision.reason === current.reason &&
        decision.decided_at === current.decided_at
      );
    })
  );
}

export async function readPolicySnapshot(
  companyId: number,
  policyId: number | null,
  signal: AbortSignal,
): Promise<PolicySnapshot | null> {
  const [versions, policy] = await Promise.all([
    policyApi.list(companyId, signal),
    policyId === null ? null : policyApi.get(companyId, policyId, signal),
  ]);
  if (policy) {
    const listed = versions.find((row) => row.policy_version_id === policyId);
    if (!listed || listed.status !== policy.status || !extendsVersion(listed, policy)) return null;
  }
  return { versions, policy };
}

export function policyFailure(error: unknown) {
  const status = error instanceof Error && "status" in error ? Number(error.status) : error;
  switch (status) {
    case 400:
    case 422:
      return { editable: true, message: t("Invalid policy data. Check the fields and JSON values.") };
    case 413:
      return { editable: true, message: t("The request exceeds the 2 MiB limit.") };
    case 401:
      return { editable: false, message: t("Session expired. Sign in again.") };
    case 403:
      return { editable: false, message: t("Policy access requires the sole active operator and a password session.") };
    case 404:
      return { editable: false, message: t("Program or policy version not found.") };
    case 409:
      return { editable: false, message: t("The policy status changed. Reload before making a decision.") };
    case 503:
      return { editable: false, message: t("Policy access is unavailable. Try again later.") };
    default:
      return { editable: false, message: t("Policy request failed. Reload to verify the current state.") };
  }
}

// Compare opaque top-level fields, not a guessed schema. Preserve nested
// numeric tokens and distinguish absence from the JSON value null.
export function normalizedChanges(before: string, after: string) {
  const from = parsePolicyObjectFields(before);
  const to = parsePolicyObjectFields(after);
  return [...new Set([...from.keys(), ...to.keys()])]
    .filter((key) => from.get(key) !== to.get(key))
    .map((key) => ({ key, before: from.get(key), after: to.get(key) }));
}

// Cleanup invalidates callbacks even when a transport ignores cancellation.
export function startRequest<T>(
  load: (signal: AbortSignal) => Promise<T>,
  success: (value: T) => void,
  failure: (error: unknown) => void,
) {
  const controller = new AbortController();
  const { signal } = controller;
  void load(signal).then(
    (value) => {
      if (!signal.aborted) success(value);
    },
    (error: unknown) => {
      if (!signal.aborted) failure(error);
    },
  );
  return () => controller.abort();
}
