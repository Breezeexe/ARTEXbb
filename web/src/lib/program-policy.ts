import { ApiError, apiFetch } from "@/lib/api-fetch";
import { currentProgramRoute, ownsProgramRoute } from "@/lib/program-route";

export type PolicyStatus = "draft" | "approved" | "revoked";
export type PolicyAction = "approve" | "revoke";

// Exact values recognized by the server; any other text is a private note.
export const standardDecisionReasonText = {
  rules_verified: "Rules verified against the source",
  scope_confirmed: "Scope and exclusions confirmed",
  rules_changed: "Program rules changed",
  program_ended: "Program participation ended",
  approval_error: "Approval issued in error",
} as const;

export const standardDecisionReasonCodes = {
  approve: ["rules_verified", "scope_confirmed"],
  revoke: ["rules_changed", "program_ended", "approval_error"],
} as const satisfies Record<PolicyAction, readonly (keyof typeof standardDecisionReasonText)[]>;

const accessSources = ["operator", "rule", "model", "system", "target_gate", "turbo", "unknown"] as const;
const accessActions = ["policy", "target", "tool"] as const;
const accessOutcomes = ["allowed", "denied", "revoked", "timeout"] as const;
const accessReasons = [
  "policy_approved",
  "policy_revoked",
  ...standardDecisionReasonCodes.approve,
  ...standardDecisionReasonCodes.revoke,
  "operator_approved",
  "operator_rejected",
  "operator_revoked",
  "rule_match",
  "model_review",
  "pin_match",
  "exempt",
  "rule_blocked",
  "resolve_failed",
  "too_many",
  "gate_unavailable",
  "gate_disabled",
  "operator_stop",
  "task_deleted",
  "cancelled",
  "timeout",
  "policy_inactive",
  "live_check_required",
  "scope_conflict",
  "retired",
  "unavailable",
] as const;

export type AccessHistoryEvent = {
  id: number;
  company_id: number;
  policy_version_id: number;
  revision: number;
  decided_at: string;
  source: (typeof accessSources)[number];
  action: (typeof accessActions)[number];
  outcome: (typeof accessOutcomes)[number];
  reason: (typeof accessReasons)[number];
  task_id?: number;
  request_id?: number;
  target_ref?: string;
};

export type AccessHistoryPage = {
  events: AccessHistoryEvent[];
  next_before?: number;
};

function isOneOf<T extends string>(choices: readonly T[], value: unknown): value is T {
  return choices.some((choice) => choice === value);
}

export type RuleItem = {
  line: number;
  kind: "scope" | "exclusion" | "prohibition" | "condition" | "clarification";
  text: string;
  rejected: boolean;
};

export type RuleReview = {
  company_id: number;
  base_policy_version_id: number;
  source_sha256: string;
  items: RuleItem[];
};

export type RuleProposal = {
  rules_review: RuleReview;
  ambiguities: { line: number; code: "missing_scope" | "unclear" | "conflict" }[];
};

export interface CreateProgramInput {
  name: string;
  source_document: string;
  review?: RuleReview;
}

export type RuleProposalWithSource = RuleProposal & { source_document: string };

export function validRuleItems(proposal: RuleProposal) {
  return proposal.rules_review.items.every((item) => item.text.trim() !== "" && isPolicyText(item.text));
}

export function withRuleItems(proposal: RuleProposalWithSource, items: RuleItem[]): RuleProposalWithSource {
  return { ...proposal, rules_review: { ...proposal.rules_review, items } };
}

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
  proposal?: RuleProposal;
  review_required?: boolean;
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

// The same read-only annotations can come from the local parser, a saved
// revision or an assistant. Do not copy lifecycle fields from a response.
export async function decodeRuleProposal(companyId: number, source: string, value: unknown): Promise<RuleProposal> {
  if (!isRecord(value) || !isRecord(value.rules_review) || !Array.isArray(value.ambiguities)) throw errorFor(500);
  const { company_id, base_policy_version_id, source_sha256, items } = value.rules_review;
  if (
    company_id !== companyId ||
    (base_policy_version_id !== 0 && !isID(base_policy_version_id)) ||
    !Array.isArray(items) ||
    !items.length ||
    items.length > 1000 ||
    typeof source_sha256 !== "string"
  )
    throw errorFor(500);
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(source));
  const hex = Array.from(new Uint8Array(digest), (byte) => byte.toString(16).padStart(2, "0")).join("");
  if (source_sha256 !== hex) throw errorFor(409);
  const lines = source.split(/\r\n|\r|\n/);
  const checked = items.map((item: unknown): RuleItem => {
    if (!isRecord(item)) throw errorFor(500);
    const { line, text, kind, rejected } = item;
    if (
      !isID(line) ||
      !lines[line - 1]?.trim() ||
      typeof text !== "string" ||
      !text.trim() ||
      !isPolicyText(text) ||
      typeof rejected !== "boolean" ||
      (kind !== "scope" &&
        kind !== "exclusion" &&
        kind !== "condition" &&
        kind !== "prohibition" &&
        kind !== "clarification")
    )
      throw errorFor(500);
    return { line, kind, text, rejected };
  });
  return {
    rules_review: { company_id, base_policy_version_id, source_sha256, items: checked },
    ambiguities: value.ambiguities.map((issue: unknown): RuleProposal["ambiguities"][number] => {
      if (!isRecord(issue)) throw errorFor(500);
      const { line, code } = issue;
      if (code === "missing_scope" && line === 0) return { line, code };
      if (!isID(line) || !lines[line - 1]?.trim() || (code !== "conflict" && code !== "unclear")) throw errorFor(500);
      return { line, code };
    }),
  };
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

async function request(path: string, signal?: AbortSignal, body?: string | Blob) {
  if (process.env.NEXT_PUBLIC_MOCK === "1") throw errorFor(503);
  const size = typeof body === "string" ? new TextEncoder().encode(body).byteLength : (body?.size ?? 0);
  if (size > maxMutationBytes) throw errorFor(413);

  const origin = currentProgramRoute();
  // The new-program page has no owner yet. Next can publish the destination
  // pathname before the form unmounts and aborts its pending request.
  const pathname = typeof window === "undefined" ? undefined : window.location.pathname;
  const isCurrent = () =>
    !signal?.aborted &&
    (origin ? ownsProgramRoute(origin.companyId, origin.policyId) : !pathname || window.location.pathname === pathname);
  const canceled = () => new DOMException("Program policy request canceled", "AbortError");
  function assertCurrent() {
    if (!isCurrent()) throw canceled();
  }
  let raw: string;
  try {
    assertCurrent();
    const response = await apiFetch(
      path,
      {
        method: body === undefined ? "GET" : "POST",
        body,
        headers:
          body === undefined ? {} : { "Content-Type": typeof body === "string" ? "application/json" : body.type },
        cache: "no-store",
        signal,
      },
      isCurrent,
    );
    assertCurrent();
    if (!response.ok) throw errorFor(response.status);
    raw = await response.text();
    assertCurrent();
  } catch (error) {
    if (!isCurrent() || (error instanceof Error && error.name === "AbortError")) throw canceled();
    if (error instanceof ApiError) throw errorFor(error.status);
    throw errorFor(0);
  }
  try {
    const data: unknown = JSON.parse(raw);
    return { data, raw, assertCurrent };
  } catch {
    throw errorFor(500);
  }
}

const ruleFormats = new Map([
  [".txt", { media: "text/plain", kind: "txt" }],
  [".md", { media: "text/markdown", kind: "markdown" }],
  [".markdown", { media: "text/markdown", kind: "markdown" }],
  [".pdf", { media: "application/pdf", kind: "pdf" }],
]);

export const policyApi = {
  async accessHistory(companyId: number, before?: number, signal?: AbortSignal): Promise<AccessHistoryPage> {
    if (before !== undefined && !isID(before)) throw errorFor(400);
    const query = before === undefined ? "" : `?before=${before}`;
    const { data } = await request(`${collectionPath(companyId)}/access-history${query}`, signal);
    if (!isRecord(data) || !Array.isArray(data.events)) throw errorFor(500);
    const seen = new Set<number>();
    const events = data.events.map((event: unknown): AccessHistoryEvent => {
      if (!isRecord(event)) throw errorFor(500);
      const {
        id,
        company_id,
        policy_version_id,
        revision,
        decided_at,
        source,
        action,
        outcome,
        reason,
        task_id,
        request_id,
        target_ref,
      } = event;
      if (
        !isID(id) ||
        id === before ||
        seen.has(id) ||
        company_id !== companyId ||
        !isID(policy_version_id) ||
        !isID(revision) ||
        typeof decided_at !== "string" ||
        !/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/.test(decided_at) ||
        !Number.isFinite(Date.parse(decided_at)) ||
        !isOneOf(accessSources, source) ||
        !isOneOf(accessActions, action) ||
        !isOneOf(accessOutcomes, outcome) ||
        !isOneOf(accessReasons, reason) ||
        (action !== "policy" && !isID(task_id)) ||
        (task_id !== undefined && !isID(task_id)) ||
        (request_id !== undefined && !isID(request_id)) ||
        (target_ref !== undefined &&
          (action !== "target" || typeof target_ref !== "string" || !/^[0-9a-f]{16}$/.test(target_ref)))
      ) {
        throw errorFor(500);
      }
      seen.add(id);
      return {
        id,
        company_id,
        policy_version_id,
        revision,
        decided_at,
        source,
        action,
        outcome,
        reason,
        task_id,
        request_id,
        target_ref,
      };
    });
    const { next_before } = data;
    if (next_before !== undefined && (!isID(next_before) || next_before !== events.at(-1)?.id)) throw errorFor(500);
    return { events, next_before };
  },

  async preview(companyId: number, file: File, signal?: AbortSignal): Promise<PolicyDraftInput> {
    const format = ruleFormats.get(file.name.slice(file.name.lastIndexOf(".")).toLowerCase());
    if (!format) throw errorFor(415);
    // Send only the file bytes. File.type may be missing or platform-specific.
    const body = file.slice(0, file.size, format.media);
    const { data } = await request(`${collectionPath(companyId)}/preview`, signal, body);
    if (
      !isRecord(data) ||
      data.company_id !== companyId ||
      data.source_type !== format.kind ||
      typeof data.source_document !== "string" ||
      !isPolicyText(data.source_document) ||
      !data.source_document.trim()
    ) {
      throw errorFor(500);
    }
    return { source_type: format.kind, source_document: data.source_document, normalized_policy: "{}" };
  },

  async reviewPage(companyId: number | null, url: string, signal?: AbortSignal): Promise<RuleProposalWithSource> {
    if (!URL.canParse(url) || url.length > 2048 || !isPolicyText(url)) throw errorFor(400);
    const page = new URL(url);
    if (page.protocol !== "https:" || page.username || page.password || page.port || page.search) throw errorFor(400);
    page.hash = "";
    const path = companyId === null ? "/programs" : collectionPath(companyId);
    const { data, assertCurrent } = await request(`${path}/rules-review`, signal, JSON.stringify({ url: page.href }));
    if (!isRecord(data) || typeof data.source_document !== "string" || !isPolicyText(data.source_document)) {
      throw errorFor(500);
    }
    const source = data.source_document;
    const proposal = await decodeRuleProposal(companyId ?? 0, source, data);
    assertCurrent();
    const lines = source.split(/\r\n|\r|\n/);
    if (
      (companyId === null && proposal.rules_review.base_policy_version_id !== 0) ||
      proposal.rules_review.items.some((item) => item.rejected || item.text !== lines[item.line - 1])
    )
      throw errorFor(500);
    return { source_document: source, ...proposal };
  },

  async createProgram(
    { name, source_document, review }: CreateProgramInput,
    signal?: AbortSignal,
  ): Promise<PolicyMetadata> {
    const normalized_policy = review ? { rules_review: review } : undefined;
    const { data } = await request("/programs", signal, JSON.stringify({ name, source_document, normalized_policy }));
    if (!isRecord(data) || !isID(data.company_id)) throw errorFor(500);
    const version = metadata(data, data.company_id);
    if (version.revision !== 1 || version.status !== "draft") throw errorFor(500);
    return version;
  },

  async parse(companyId: number, source: string, signal?: AbortSignal): Promise<RuleProposal> {
    if (!isPolicyText(source) || !source.trim()) throw errorFor(400);
    const { data, assertCurrent } = await request(
      `${collectionPath(companyId)}/parse`,
      signal,
      JSON.stringify({ source_document: source }),
    );
    const proposal = await decodeRuleProposal(companyId, source, data);
    assertCurrent();
    return proposal;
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
    const { data, raw, assertCurrent } = await request(versionPath(companyId, policyId), signal);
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
    const proposal = Object.hasOwn(data.normalized_policy, "rules_review")
      ? await decodeRuleProposal(companyId, data.source_document, {
          rules_review: data.normalized_policy.rules_review,
          ambiguities: data.ambiguities,
        })
      : undefined;
    assertCurrent();
    return {
      ...metadata(data, companyId, policyId),
      ...(proposal ? { proposal } : {}),
      ...(data.review_required === true ? { review_required: true } : {}),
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
