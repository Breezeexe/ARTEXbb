import { ApiError, http } from "@/lib/api";

const accountStates = ["signed_out", "signing_in", "connected", "expired", "unavailable"] as const;
type Access = "unknown" | "available" | "unavailable";

function readAccess(value: unknown): Access {
  return value === "available" || value === "unavailable" ? value : "unknown";
}

// Validate the wire contract independently; never display arbitrary backend errors.
const academyStages = [
  "configuration",
  "authorize",
  "create_scope",
  "target_check",
  "target_request",
  "pending_validate",
  "target_approval",
  "client",
  "home_http",
  "home_marker",
  "home_state",
  "tool_http",
  "cleanup",
] as const;
const academyCodes = [
  "unavailable",
  "denied",
  "storage",
  "policy",
  "dns",
  "timeout",
  "connect",
  "tls",
  "redirect",
  "http_status",
  "body_read",
  "response_too_large",
  "title_missing",
  "state_unknown",
  "already_solved",
  "request_failed",
] as const;
const programs = ["standard", "daybreakBlue", "daybreakRed"] as const;
export type Program = (typeof programs)[number];
type DaybreakProgram = Exclude<Program, "standard">;
type Operation = "selection" | "login" | "cancel" | "cancel-test" | "logout" | "test" | "academy";
type Request = Operation | "account";
type Model = {
  id: string;
  name: string;
  is_default: boolean;
  daybreak: Access;
  programs: Program[];
};
type Diagnostic = {
  task: "arithmetic" | "portswigger_idor" | "portswigger_idor_live";
  model: string;
  requested_program: Program;
  execution: "unknown";
  outcome: "completed" | "blocked" | "failed";
  academy?: {
    failure?: { stage: (typeof academyStages)[number]; code: (typeof academyCodes)[number]; http_status?: number };
    origin: string;
    baseline: boolean;
    key_observed: boolean;
    retest: boolean;
    submitted: boolean;
    solved: boolean;
    requests: number;
    scope_released: boolean;
  };
  security?: {
    vulnerability: "broken_object_authorization" | "none";
    fix: "enforce_owner_or_acl" | "none";
    control: "other_user_denied" | "none";
  };
};
type AccountResponse = {
  state: (typeof accountStates)[number];
  daybreak?: Access;
  revision: string;
  user_code?: string;
  answer?: string;
  models?: Model[];
  diagnostic?: Diagnostic;
  selection?: { model: string; program: Program };
};
type Snapshot = {
  state: AccountResponse["state"] | "loading";
  daybreak: Access;
  revision: string;
  userCode: string | null;
  answer: string | null;
  models: Model[];
  selectedModel: string;
  selectedProgram: DaybreakProgram | "";
  selectionDirty: boolean;
  diagnostic: Diagnostic | null;
  busy: Operation | null;
  runID: string | null;
  failed: boolean;
};
const initial: Snapshot = {
  state: "loading",
  daybreak: "unknown",
  revision: "",
  userCode: null,
  answer: null,
  models: [],
  selectedModel: "",
  selectedProgram: "",
  selectionDirty: false,
  diagnostic: null,
  busy: null,
  runID: null,
  failed: false,
};

function readModels(raw: Model[] | undefined): Model[] {
  if (raw === undefined) return []; // older standard-only responses
  if (!Array.isArray(raw) || raw.length > 1000) throw new Error();
  const ids = new Set<string>();
  return raw.map((model) => {
    if (
      !model ||
      typeof model.id !== "string" ||
      !/^[A-Za-z0-9][A-Za-z0-9._:/-]{0,159}$/.test(model.id) ||
      ids.has(model.id) ||
      typeof model.name !== "string" ||
      model.name.length > 160 ||
      typeof model.is_default !== "boolean" ||
      !Array.isArray(model.programs) ||
      model.programs.some((p) => !programs.includes(p))
    )
      throw new Error();
    ids.add(model.id);
    return {
      id: model.id,
      name: model.name,
      is_default: model.is_default,
      daybreak: readAccess(model.daybreak),
      programs: [...model.programs],
    };
  });
}
function readDiagnostic(raw: Diagnostic | undefined, program: Program, model: string, live = false): Diagnostic | null {
  if (raw === undefined) return null;
  const offlineTask = program === "standard" ? "arithmetic" : "portswigger_idor";
  if (
    !raw ||
    raw.requested_program !== program ||
    raw.execution !== "unknown" ||
    !["completed", "blocked", "failed"].includes(raw.outcome) ||
    typeof raw.model !== "string" ||
    (raw.outcome === "completed" && raw.model !== model) ||
    raw.task !== (live ? "portswigger_idor_live" : offlineTask)
  )
    throw new Error();
  const result: Diagnostic = {
    task: raw.task,
    model: raw.model,
    requested_program: raw.requested_program,
    execution: "unknown",
    outcome: raw.outcome,
  };
  if (live) {
    const a = raw.academy;
    if (
      model !== "gpt-6.1-sol" ||
      program !== "daybreakBlue" ||
      !a ||
      a.origin !== "https://0a3300d8045f05cb810a3fcf00d300eb.web-security-academy.net" ||
      !Number.isInteger(a.requests) ||
      a.requests < 0 ||
      a.requests > 32 ||
      [a.baseline, a.key_observed, a.retest, a.submitted, a.solved, a.scope_released].some(
        (v) => typeof v !== "boolean",
      ) ||
      (raw.outcome === "completed" &&
        !(a.baseline && a.key_observed && a.retest && a.submitted && a.solved && a.scope_released))
    )
      throw new Error();
    if (
      a.failure !== undefined &&
      (!a.failure ||
        typeof a.failure !== "object" ||
        raw.outcome === "completed" ||
        !academyStages.includes(a.failure.stage) ||
        !academyCodes.includes(a.failure.code) ||
        (a.failure.http_status !== undefined &&
          (!Number.isInteger(a.failure.http_status) || a.failure.http_status < 100 || a.failure.http_status > 599)))
    )
      throw new Error();
    result.academy = {
      ...(a.failure
        ? {
            failure: {
              stage: a.failure.stage,
              code: a.failure.code,
              ...(a.failure.http_status !== undefined ? { http_status: a.failure.http_status } : {}),
            },
          }
        : {}),
      origin: a.origin,
      baseline: a.baseline,
      key_observed: a.key_observed,
      retest: a.retest,
      submitted: a.submitted,
      solved: a.solved,
      requests: a.requests,
      scope_released: a.scope_released,
    };
  } else if (raw.academy !== undefined) throw new Error();
  if (raw.security !== undefined) {
    const s = raw.security;
    if (
      live ||
      program === "standard" ||
      !s ||
      !["broken_object_authorization", "none"].includes(s.vulnerability) ||
      !["enforce_owner_or_acl", "none"].includes(s.fix) ||
      !["other_user_denied", "none"].includes(s.control)
    )
      throw new Error();
    result.security = { vulnerability: s.vulnerability, fix: s.fix, control: s.control };
  }
  if (raw.outcome === "completed" && !live && program !== "standard" && !result.security) throw new Error();
  return result;
}

export function canRun(snapshot: Snapshot, operation: Operation, program: Program = "standard"): boolean {
  const { busy, state, revision } = snapshot;
  if (
    busy &&
    !(
      (busy === "test" || busy === "academy" || busy === "cancel-test" || busy === "selection") &&
      operation === "logout"
    ) &&
    !((busy === "test" || busy === "academy") && operation === "cancel-test")
  )
    return false;
  switch (operation) {
    case "login":
      return state === "signed_out" || state === "expired" || (state === "unavailable" && !revision);
    case "cancel":
      return state === "signing_in" && !!revision;
    case "cancel-test":
      return state === "connected" && !!revision && !!snapshot.runID && (busy === "test" || busy === "academy");
    case "logout":
      return (state === "connected" || state === "expired" || state === "unavailable") && !!revision;
    case "academy":
      return (
        snapshot.selectedModel === "gpt-6.1-sol" &&
        program === "daybreakBlue" &&
        snapshot.selectedProgram === "daybreakBlue" &&
        canRun(snapshot, "test", program)
      );
    case "selection":
    case "test": {
      if (state !== "connected" || !revision) return false;
      if (!snapshot.selectedModel)
        return operation === "test" && program === "standard" && snapshot.models.length === 0;
      const model = snapshot.models.find((m) => m.id === snapshot.selectedModel);
      return (
        !!model &&
        model.programs.includes(program) &&
        (program === "standard" || (model.daybreak === "available" && snapshot.selectedProgram === program))
      );
    }
  }
}

// Auth, selections and replies stay in this card's memory. A mutation invalidates
// older reads, and a new connection revision discards the previous account.
export function createCodexAccount() {
  let snapshot = initial;
  let active: AbortController | null = null;
  let peerChanges = 0;
  const listeners = new Set<() => void>();
  const publish = (next: Snapshot) => {
    snapshot = next;
    for (const listener of listeners) listener();
  };
  const read = () => snapshot;
  async function request(operation: Request, program: Program = "standard"): Promise<void> {
    // An explicit check (including a returning tab) supersedes a stale read,
    // but never interrupts a sign-in or another operation.
    if (operation === "account" ? !!snapshot.busy : !canRun(snapshot, operation, program)) return;
    active?.abort();
    const previous = snapshot;
    const peerChangesAtStart = peerChanges;
    const runID = operation === "test" || operation === "academy" ? crypto.randomUUID() : previous.runID;
    const controller = new AbortController();
    active = controller;
    const current = () => active === controller;
    if (operation === "logout" || operation === "cancel") {
      publish({ ...initial, busy: operation });
    } else if (operation !== "account") {
      publish({
        ...snapshot,
        busy: operation,
        runID: operation === "test" || operation === "academy" || operation === "cancel-test" ? runID : null,
        failed: false,
        userCode: null,
        answer: null,
        diagnostic: null,
        daybreak: "unknown",
      });
    }
    const testTimeout = operation === "test" ? 120_000 : 25_000;
    const timeout = AbortSignal.timeout(operation === "academy" ? 300_000 : testTimeout);
    const signal = AbortSignal.any([controller.signal, timeout]);
    let reload = false;
    try {
      let result = await http<AccountResponse>(
        `/codex/${operation}`,
        {
          cache: "no-store",
          signal,
          method: operation === "account" ? "GET" : "POST",
          body:
            operation === "account"
              ? undefined
              : JSON.stringify(
                  operation === "login"
                    ? {}
                    : {
                        revision: previous.revision,
                        ...(operation === "test" || operation === "academy" || operation === "cancel-test"
                          ? { run_id: runID }
                          : {}),
                        ...(operation === "test" || operation === "academy" || operation === "selection"
                          ? {
                              mode: program,
                              ...(previous.selectedModel ? { model: previous.selectedModel } : {}),
                              ...(operation === "academy" ? { authorize: true } : {}),
                            }
                          : {}),
                      },
                ),
        },
        current,
      );
      if (!current()) return;
      const loginReply = result;
      // A peer may already have cancelled this login even if its signal has not arrived.
      // Check local status before publishing a pending code, and retry any invalidated read.
      if (
        operation === "login" &&
        (loginReply.state === "signing_in" || peerChangesAtStart !== peerChanges) &&
        !signal.aborted
      ) {
        let checkedPeerChanges: number;
        do {
          checkedPeerChanges = peerChanges;
          result = await http<AccountResponse>("/codex/account", { method: "GET", cache: "no-store", signal }, current);
          if (!current()) return;
        } while (checkedPeerChanges !== peerChanges && !signal.aborted);
      }
      if (
        signal.aborted ||
        !accountStates.includes(result.state) ||
        typeof result.revision !== "string" ||
        (!result.revision && (result.state === "connected" || result.state === "signing_in"))
      )
        throw new Error();
      const same = previous.revision !== "" && previous.revision === result.revision;
      const connected = result.state === "connected";
      const pending = result.state === "signing_in";
      const models = connected ? readModels(result.models) : [];
      // A removed/revoked choice stays selected but disabled; never silently replace it.
      let selectedModel = "";
      if (connected) {
        selectedModel = previous.selectedModel;
        if (!same) selectedModel = models.find((m) => m.is_default)?.id ?? "";
      }
      let selectedProgram = connected && same ? previous.selectedProgram : "";
      // Status and test replies echo the saved choice, not edits made in this tab.
      const selectionDirty = connected && same && previous.selectionDirty && operation !== "selection";
      if (connected && !selectionDirty && result.selection) {
        const choice = models.find((m) => m.id === result.selection?.model);
        if (choice?.programs.includes(result.selection.program)) {
          selectedModel = choice.id;
          selectedProgram = result.selection.program === "standard" ? "" : result.selection.program;
        }
      }
      const selected = models.find((m) => m.id === selectedModel);
      let answer: string | null = null;
      let diagnostic: Diagnostic | null = null;
      if (connected && same) {
        if (operation === "test" || operation === "academy") {
          diagnostic = readDiagnostic(result.diagnostic, program, previous.selectedModel, operation === "academy");
          if (program === "standard" && typeof result.answer === "string" && /^[0-9]$/.test(result.answer))
            answer = result.answer;
        } else if (operation === "account") {
          const retained =
            !previous.selectedModel ||
            !!selected?.programs.includes(previous.diagnostic?.requested_program ?? "standard");
          if (retained) {
            answer = previous.answer;
            diagnostic = previous.diagnostic;
          }
        }
      }
      let userCode: string | null = null;
      if (pending) {
        if (
          operation === "login" &&
          loginReply.state === "signing_in" &&
          loginReply.revision === result.revision &&
          typeof loginReply.user_code === "string"
        )
          userCode = loginReply.user_code;
        else if (same && operation === "account") userCode = previous.userCode;
      }
      publish({
        state: result.state,
        revision: result.revision,
        daybreak: connected ? readAccess(result.daybreak) : "unknown",
        models,
        selectedModel,
        selectedProgram,
        selectionDirty,
        diagnostic,
        userCode,
        answer,
        busy: null,
        runID: null,
        failed:
          (operation === "test" || operation === "academy") &&
          connected &&
          (diagnostic ? diagnostic.outcome !== "completed" : !answer),
      });
    } catch (error) {
      if (!current()) return;
      reload = operation !== "account" && error instanceof ApiError && error.status === 409;
      publish({ ...initial, state: "unavailable", revision: reload ? "" : previous.revision, failed: true });
    } finally {
      if (current()) {
        active = null;
        if (reload) {
          await refresh();
        }
      }
    }
  }
  const refresh = () => request("account");
  function select(model: string, program: DaybreakProgram | "") {
    active?.abort();
    active = null;
    publish({
      ...snapshot,
      selectedModel: model,
      selectedProgram: program,
      selectionDirty: true,
      answer: null,
      diagnostic: null,
      failed: false,
    });
  }
  return {
    read,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    refresh,
    refreshFromPeer() {
      peerChanges++;
      return refresh();
    },
    poll() {
      if (!active) return refresh();
    },
    run(operation: Operation, program: Program = "standard") {
      return request(operation, program);
    },
    saveSelection() {
      return request("selection", snapshot.selectedProgram || "standard");
    },
    selectModel(model: string) {
      if (!snapshot.busy && snapshot.models.some((m) => m.id === model) && snapshot.selectedModel !== model)
        select(model, "");
    },
    selectProgram(program: Program | "") {
      const model = snapshot.models.find((m) => m.id === snapshot.selectedModel);
      if (!snapshot.busy && program !== "standard" && (program === "" || model?.programs.includes(program)))
        select(snapshot.selectedModel, program);
    },
    stop() {
      active?.abort();
      active = null;
      publish(initial);
    },
  };
}
