import { t } from "@/i18n";
import { type PolicyDetail, type PolicyMetadata, parsePolicyObjectFields, policyApi } from "@/lib/program-policy";
import { ownsProgramRoute } from "@/lib/program-route";

export type PolicySnapshot = {
  versions: PolicyMetadata[];
  policy: PolicyDetail | null;
  // Only an authorized list followed by a temporary document outage can
  // supply read-only navigation. Never turn that list into a writable view.
  unavailable?: true;
};

// Revision numbers are assigned per program. Drafts never displace a decision;
// revocation leaves a gap, it does not reinstate an earlier approval.
function latestDecision(versions: Iterable<PolicyMetadata>, companyId: number) {
  let latest: PolicyMetadata | undefined;
  for (const row of versions) {
    if (row.company_id === companyId && row.status !== "draft" && (!latest || row.revision > latest.revision)) {
      latest = row;
    }
  }
  return latest;
}

export function currentRevision(versions: PolicyMetadata[], companyId: number) {
  const latest = latestDecision(versions, companyId);
  return latest?.status === "approved" ? latest : undefined;
}

// The mounted Programs page owns the floor across History/Detail changes.
// Only decoded metadata enters it, never a document or an in-flight request.
export function policySession() {
  const floors = new Map<string, PolicyMetadata>();
  return {
    floor(companyId: number, policyId: number | null) {
      if (policyId === null) return latestDecision(floors.values(), companyId);
      return floors.get(`${companyId}:${policyId}`);
    },
    confirm(companyId: number, policyId: number | null, read: PolicySnapshot): PolicySnapshot | null {
      const { versions, policy } = read;
      // Only substitute known metadata for an exact earlier audit prefix.
      // A stale row can never unlock a decision or supply a current document.
      const rows = [];
      for (const row of versions) {
        const known = this.floor(companyId, row.policy_version_id);
        if (!known || extendsVersion(known, row)) rows.push(row);
        else if (row.policy_version_id !== policy?.policy_version_id && extendsVersion(row, known)) rows.push(known);
        else return null;
      }
      const latest = latestDecision(rows, companyId);
      const known = this.floor(companyId, null);
      if (known && (policyId === null || latest) && (!latest || latest.revision < known.revision)) return null;
      const current = latest?.status === "approved" ? latest : undefined;
      if (policyId === null && !read.unavailable && current?.policy_version_id !== policy?.policy_version_id)
        return null;
      if (policy) {
        const row = rows.find((v) => v.policy_version_id === policy.policy_version_id);
        if (!row || !this.accept(row)) return null;
      }
      // Revocation is terminal. Even an overview without a document must
      // remember it so a late approval cannot bring the old text back.
      if (latest?.status === "revoked" && !this.accept(latest)) return null;
      return { ...read, versions: rows };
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
  const [versions, selected] = await Promise.all([
    policyApi.list(companyId, signal),
    policyId === null ? null : policyApi.get(companyId, policyId, signal),
  ]);
  const current = policyId === null ? currentRevision(versions, companyId) : undefined;
  // Next can publish the next route before React aborts this effect. Do not
  // start a follow-up GET (or let its 401 affect the new route) in that gap.
  if (current && !ownsProgramRoute(companyId, policyId)) return null;
  let policy = selected;
  if (current) {
    try {
      policy = await policyApi.get(companyId, current.policy_version_id, signal);
    } catch (error) {
      if (error instanceof Error && "status" in error && error.status === 503)
        return { versions, policy: null, unavailable: true };
      throw error;
    }
  }
  if (policy) {
    const listed = versions.find((row) => row.policy_version_id === policy.policy_version_id);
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
