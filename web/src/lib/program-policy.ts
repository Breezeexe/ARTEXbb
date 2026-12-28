import { ApiError, apiFetch } from "@/lib/api-fetch";
import { currentProgramRoute, ownsProgramRoute } from "@/lib/program-route";

export type PolicyStatus = "draft" | "approved" | "revoked";
export type PolicyAction = "approve" | "revoke";

interface PolicyDecision {
  status: "approved" | "revoked";
  actor_id: number;
  reason: string;
  decided_at: string;
}

export interface PolicyMetadata {
  company_id: number;
  policy_version_id: number;
  revision: number;
  version_label: string;
  source_type: string;
  source_url?: string;
  status: PolicyStatus;
  created_by: string;
  created_at: string;
  content_sha256: string;
  decisions: PolicyDecision[];
}

type JSONValue = string | number | boolean | null | JSONObject | JSONValue[];
type JSONObject = { [key: string]: JSONValue };

// The Go wire DTO uses a JSON object and array, not strings.
interface PolicyDetailResponse extends PolicyMetadata {
  source_document: string;
  normalized_policy: JSONObject;
  ambiguities: JSONValue[];
}

interface PolicyDraftRequest {
  version_label?: string;
  source_type: string;
  source_url?: string;
  source_document: string;
  normalized_policy: JSONObject;
  ambiguities?: JSONValue[];
}

interface PolicyDecisionRequest {
  reason: string;
  expected_status: "draft" | "approved";
}

// Keep the opaque JSON as text at the UI boundary so that round trips do not
// change any numbers or other tokens accepted by the server.
export interface PolicyDetail extends Omit<PolicyDetailResponse, "normalized_policy" | "ambiguities"> {
  normalized_policy: string;
  ambiguities: string;
}

export interface PolicyDraftInput extends Omit<PolicyDraftRequest, "normalized_policy" | "ambiguities"> {
  normalized_policy: string;
  ambiguities?: string;
}

const maxMutationBytes = 2 << 20;
const errorFor = (status: number) => new ApiError("Program policy request failed", status);
const isID = (value: unknown): value is number => typeof value === "number" && Number.isSafeInteger(value) && value > 0;
const decisionCounts = { draft: 0, approved: 1, revoked: 2 };
const isRecord = (value: unknown): value is Record<string, unknown> =>
  value !== null && typeof value === "object" && !Array.isArray(value);

export function isPolicyText(value: string) {
  return typeof value === "string" && !value.includes("\0") && !/[\uD800-\uDFFF]/u.test(value);
}

export function isPolicyJSON(value: string, root: "{" | "[") {
  if (typeof value !== "string" || !value.trimStart().startsWith(root)) return false;
  try {
    JSON.parse(value);
    return true;
  } catch {
    return false;
  }
}

function collectionPath(companyId: number) {
  if (!isID(companyId)) throw errorFor(400);
  return `/companies/${companyId}/policy-versions`;
}

function versionPath(companyId: number, policyId: number) {
  if (!isID(policyId)) throw errorFor(400);
  return `${collectionPath(companyId)}/${policyId}`;
}

function draftBody(input: PolicyDraftInput) {
  // All non-JSON fields are explicitly selected. Never spread a caller object
  // into the request (company, status, creator, and other fields are server-owned).
  const { version_label, source_type, source_url, source_document, normalized_policy, ambiguities } = input;
  if (
    !isPolicyText(source_type) ||
    !/\P{White_Space}/u.test(source_type) ||
    !isPolicyText(source_document) ||
    source_document.length === 0 ||
    (version_label !== undefined && !isPolicyText(version_label)) ||
    (source_url !== undefined && !isPolicyText(source_url)) ||
    !isPolicyJSON(normalized_policy, "{") ||
    (ambiguities !== undefined && !isPolicyJSON(ambiguities, "["))
  ) {
    throw errorFor(400);
  }

  const fields = JSON.stringify({ version_label, source_type, source_url, source_document });
  // The raw values are already validated as complete JSON values of the
  // required shapes. Do not stringify the result of JSON.parse here.
  return `${fields.slice(0, -1)},"normalized_policy":${normalized_policy}${
    ambiguities === undefined ? "" : `,"ambiguities":${ambiguities}`
  }}`;
}

function metadata(value: unknown, companyId: number, policyId?: number): PolicyMetadata {
  if (!isRecord(value)) throw errorFor(500);
  const {
    company_id,
    policy_version_id,
    revision,
    version_label,
    source_type,
    source_url,
    status,
    created_by,
    created_at,
    content_sha256,
    decisions,
  } = value;
  if (
    company_id !== companyId ||
    !isID(policy_version_id) ||
    (policyId !== undefined && policy_version_id !== policyId) ||
    !isID(revision) ||
    typeof version_label !== "string" ||
    typeof source_type !== "string" ||
    (source_url !== undefined && typeof source_url !== "string") ||
    (status !== "draft" && status !== "approved" && status !== "revoked") ||
    typeof created_by !== "string" ||
    typeof created_at !== "string" ||
    typeof content_sha256 !== "string" ||
    !Array.isArray(decisions) ||
    decisions.length !== decisionCounts[status]
  ) {
    throw errorFor(500);
  }

  return {
    company_id,
    policy_version_id,
    revision,
    version_label,
    source_type,
    source_url,
    status,
    created_by,
    created_at,
    content_sha256,
    decisions: decisions.map((decision: unknown, index) => {
      const expectedStatus = index === 0 ? "approved" : "revoked";
      if (
        !isRecord(decision) ||
        decision.status !== expectedStatus ||
        !isID(decision.actor_id) ||
        typeof decision.reason !== "string" ||
        typeof decision.decided_at !== "string"
      ) {
        throw errorFor(500);
      }
      return {
        status: expectedStatus,
        actor_id: decision.actor_id,
        reason: decision.reason,
        decided_at: decision.decided_at,
      };
    }),
  };
}

// Read complete top-level members directly from an already validated object.
// Walk structural characters outside escaped strings without converting numbers.
function objectFields(raw: string) {
  let depth = 0;
  let keyStart = 0;
  let valueStart = 0;
  let key: string | undefined;
  const fields = new Map<string, string>();
  for (let i = 0; i < raw.length; i++) {
    switch (raw[i]) {
      case '"':
        for (++i; raw[i] !== '"'; i++) {
          if (raw[i] === "\\") i++;
        }
        break;
      case ":":
        if (depth === 1) {
          key = JSON.parse(raw.slice(keyStart, i)) as string;
          valueStart = i + 1;
        }
        break;
      case ",":
      case "}":
        if (depth === 1) {
          if (key !== undefined) fields.set(key, raw.slice(valueStart, i).trim());
          key = undefined;
          keyStart = i + 1;
        }
        if (raw[i] === "}") depth--;
        break;
      case "{":
        if (depth === 0) keyStart = i + 1;
        depth++;
        break;
      case "[":
        depth++;
        break;
      case "]":
        depth--;
        break;
    }
  }
  return fields;
}

export function parsePolicyObjectFields(raw: string): Map<string, string> {
  if (!isPolicyJSON(raw, "{")) throw errorFor(400);
  return objectFields(raw);
}

async function request(path: string, signal?: AbortSignal, body?: string) {
  if (process.env.NEXT_PUBLIC_MOCK === "1") throw errorFor(503);
  if (body !== undefined && new TextEncoder().encode(body).byteLength > maxMutationBytes) throw errorFor(413);

  const origin = currentProgramRoute();
  // The new-program page has no owner yet. Next can publish the destination
  // pathname before the form unmounts and aborts its pending request.
  const pathname = typeof window === "undefined" ? undefined : window.location.pathname;
  const isCurrent = () =>
    !signal?.aborted &&
    (origin ? ownsProgramRoute(origin.companyId, origin.policyId) : !pathname || window.location.pathname === pathname);
  let raw: string;
  try {
    signal?.throwIfAborted();
    const response = await apiFetch(
      path,
      {
        method: body === undefined ? "GET" : "POST",
        body,
        ...(body === undefined ? {} : { headers: { "Content-Type": "application/json" } }),
        cache: "no-store",
        signal,
      },
      isCurrent,
    );
    if (!isCurrent()) throw new DOMException("Program policy request canceled", "AbortError");
    if (!response.ok) throw errorFor(response.status);
    raw = await response.text();
    if (!isCurrent()) throw new DOMException("Program policy request canceled", "AbortError");
  } catch (error) {
    if (signal?.aborted || (error instanceof Error && error.name === "AbortError"))
      throw new DOMException("Program policy request canceled", "AbortError");
    if (error instanceof ApiError) throw errorFor(error.status);
    throw errorFor(0);
  }
  try {
    const data: unknown = JSON.parse(raw);
    return { data, raw };
  } catch {
    throw errorFor(500);
  }
}

export const policyApi = {
  async createProgram(
    { name, source_document }: { name: string; source_document: string },
    signal?: AbortSignal,
  ): Promise<PolicyMetadata> {
    const { data } = await request("/programs", signal, JSON.stringify({ name, source_document }));
    if (!isRecord(data) || !isID(data.company_id)) throw errorFor(500);
    const version = metadata(data, data.company_id);
    if (version.revision !== 1 || version.status !== "draft") throw errorFor(500);
    return version;
  },

  async list(companyId: number, signal?: AbortSignal): Promise<PolicyMetadata[]> {
    const { data } = await request(collectionPath(companyId), signal);
    if (!Array.isArray(data)) throw errorFor(500);
    const ids = new Set<number>();
    const revisions = new Set<number>();
    return data.map((item) => {
      const row = metadata(item, companyId);
      if (ids.has(row.policy_version_id) || revisions.has(row.revision)) throw errorFor(500);
      ids.add(row.policy_version_id);
      revisions.add(row.revision);
      return row;
    });
  },

  async get(companyId: number, policyId: number, signal?: AbortSignal): Promise<PolicyDetail> {
    const { data, raw } = await request(versionPath(companyId, policyId), signal);
    if (
      !isRecord(data) ||
      typeof data.source_document !== "string" ||
      !isRecord(data.normalized_policy) ||
      !Array.isArray(data.ambiguities)
    ) {
      throw errorFor(500);
    }
    const fields = objectFields(raw);
    const normalized_policy = fields.get("normalized_policy");
    const ambiguities = fields.get("ambiguities");
    if (normalized_policy === undefined || ambiguities === undefined) throw errorFor(500);
    return {
      ...metadata(data, companyId, policyId),
      source_document: data.source_document,
      normalized_policy,
      ambiguities,
    };
  },

  async create(companyId: number, input: PolicyDraftInput, signal?: AbortSignal): Promise<PolicyMetadata> {
    const { data } = await request(collectionPath(companyId), signal, draftBody(input));
    const version = metadata(data, companyId);
    if (version.status !== "draft") throw errorFor(500);
    return version;
  },

  async decide(
    companyId: number,
    policyId: number,
    action: PolicyAction,
    reason: string,
    signal?: AbortSignal,
  ): Promise<PolicyMetadata> {
    if ((action !== "approve" && action !== "revoke") || !isPolicyText(reason) || !/\P{White_Space}/u.test(reason)) {
      throw errorFor(400);
    }
    const body: PolicyDecisionRequest = { expected_status: action === "approve" ? "draft" : "approved", reason };
    const { data } = await request(`${versionPath(companyId, policyId)}/${action}`, signal, JSON.stringify(body));
    const version = metadata(data, companyId, policyId);
    if (version.status !== (action === "approve" ? "approved" : "revoked")) throw errorFor(500);
    return version;
  },
};
