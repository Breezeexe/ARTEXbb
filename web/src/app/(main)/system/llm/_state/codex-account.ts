import { ApiError, http } from "@/lib/api";

const accountStates = ["signed_out", "signing_in", "connected", "expired", "unavailable"] as const;
const accessStates = ["unknown", "available", "unavailable"] as const;

type Operation = "login" | "cancel" | "logout" | "test";
type Request = Operation | "account";

type AccountResponse = {
  state: (typeof accountStates)[number];
  daybreak: (typeof accessStates)[number];
  revision: string;
  user_code?: string;
  answer?: string;
};

type Snapshot = {
  state: AccountResponse["state"] | "loading";
  daybreak: AccountResponse["daybreak"];
  revision: string;
  userCode: string | null;
  answer: string | null;
  busy: Operation | null;
  failed: boolean;
};

const initial: Snapshot = {
  state: "loading",
  daybreak: "unknown",
  revision: "",
  userCode: null,
  answer: null,
  busy: null,
  failed: false,
};

export function canRun({ busy, state, revision }: Snapshot, operation: Operation): boolean {
  // Signing out supersedes an in-flight connectivity test.
  if (busy && !(busy === "test" && operation === "logout")) return false;
  switch (operation) {
    case "login":
      return state === "signed_out" || state === "expired" || (state === "unavailable" && !revision);
    case "cancel":
      return state === "signing_in" && !!revision;
    case "logout":
      return (state === "connected" || state === "expired" || state === "unavailable") && !!revision;
    case "test":
      return state === "connected" && !!revision;
  }
}

// Device codes and test replies stay in this card's memory, not in the shared
// query cache. A mutation invalidates older reads, even if fetch delivers one
// after abort; a newer server revision discards the previous account's data.
export function createCodexAccount() {
  let snapshot = initial;
  let active: AbortController | null = null;
  const listeners = new Set<() => void>();
  const publish = (next: Snapshot) => {
    snapshot = next;
    for (const listener of listeners) listener();
  };
  const read = () => snapshot;

  async function request(operation: Request): Promise<void> {
    if (operation === "account" ? !!active : !canRun(snapshot, operation)) return;
    active?.abort();
    const previous = snapshot;
    const controller = new AbortController();
    active = controller;
    const current = () => active === controller;
    if (operation !== "account") {
      publish({ ...snapshot, busy: operation, failed: false, userCode: null, answer: null, daybreak: "unknown" });
    }
    const timeout = AbortSignal.timeout(operation === "test" ? 120_000 : 25_000);
    const signal = AbortSignal.any([controller.signal, timeout]);
    let reload = false;
    try {
      const result = await http<AccountResponse>(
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
                    : { revision: previous.revision, ...(operation === "test" ? { mode: "standard" } : {}) },
                ),
        },
        current,
      );
      if (!current()) return;
      if (
        signal.aborted ||
        !accountStates.includes(result.state) ||
        !accessStates.includes(result.daybreak) ||
        typeof result.revision !== "string"
      ) {
        throw new Error();
      }
      const same = previous.revision !== "" && previous.revision === result.revision;
      const connected = result.state === "connected" && result.revision !== "";
      const pending = result.state === "signing_in" && result.revision !== "";
      let answer: string | null = null;
      if (connected && same) {
        if (operation === "test" && typeof result.answer === "string") answer = result.answer;
        else if (operation === "account") answer = previous.answer;
      }
      let userCode: string | null = null;
      if (pending) {
        if (operation === "login" && typeof result.user_code === "string") userCode = result.user_code;
        else if (same && operation === "account") userCode = previous.userCode;
      }
      publish({
        state: result.state,
        revision: result.revision,
        daybreak: connected ? result.daybreak : "unknown",
        busy: null,
        failed: operation === "test" && connected && !answer,
        userCode,
        answer,
      });
    } catch (error) {
      if (!current()) return;
      reload = error instanceof ApiError && error.status === 409;
      publish({ ...initial, state: "unavailable", revision: reload ? "" : previous.revision, failed: true });
    } finally {
      if (current()) {
        active = null;
        if (reload) await refresh();
      }
    }
  }

  const refresh = () => request("account");
  return {
    read,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    refresh,
    run(operation: Operation) {
      return request(operation);
    },
    stop() {
      active?.abort();
      active = null;
      publish(initial);
    },
  };
}
