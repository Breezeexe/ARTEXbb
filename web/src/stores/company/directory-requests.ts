import { isCompanyDirectory } from "@/lib/company-directory";
import type { Company } from "@/lib/types";

export type Directory = { revision: number; rows: Company[] };
export type DirectoryFailure = { revision: number; status: number };

// The picker, Programs and Assets share one catalog. A newer pending read
// defers publication; if it fails, keep the newest valid fallback and the
// newer error. A successful DELETE discards all pre-delete responses.
export function directoryRequests(commit: (snapshot: Directory) => void, report: (failure: DirectoryFailure) => void) {
  let latest = 0;
  type PendingResult<T> = { value: T; active: () => boolean };
  let candidate: PendingResult<Directory> | undefined;
  let failure: PendingResult<DirectoryFailure> | undefined;
  const pending = new Map<number, AbortController>();

  function invalidate() {
    candidate = undefined;
    failure = undefined;
    const interrupted = [...pending.values()];
    pending.clear();
    for (const controller of interrupted) controller.abort();
  }

  function publish() {
    if (failure && !failure.active()) failure = undefined;
    if (candidate && !candidate.active()) candidate = undefined;
    let waiting = 0;
    for (const revision of pending.keys()) waiting = revision;
    if (failure && failure.value.revision > waiting) {
      report(failure.value);
      failure = undefined;
    }
    if (candidate && candidate.value.revision > waiting) {
      const winner = candidate;
      invalidate();
      if (winner.active()) commit(winner.value);
    }
  }

  function loadDirectory(
    load: (signal: AbortSignal, isCurrent: () => boolean) => Promise<Company[]>,
    active: () => boolean = () => true,
  ) {
    const revision = ++latest;
    const controller = new AbortController();
    pending.set(revision, controller);
    const isCurrent = () => revision === latest && pending.has(revision) && active();
    function complete() {
      if (!pending.delete(revision)) return false;
      if (active()) return true;
      publish();
      return false;
    }
    function fail(error: unknown) {
      if (!complete()) return;
      if ((!candidate || revision > candidate.value.revision) && (!failure || revision > failure.value.revision)) {
        const status = error instanceof Error && "status" in error ? Number(error.status) : 0;
        failure = { value: { revision, status }, active };
      }
      publish();
    }
    void load(controller.signal, isCurrent).then((rows) => {
      if (!isCompanyDirectory(rows)) return fail(new Error("Invalid company directory"));
      if (!complete()) return;
      if (!candidate || revision > candidate.value.revision) candidate = { value: { revision, rows }, active };
      if (failure && failure.value.revision < revision) failure = undefined;
      publish();
    }, fail);
    return {
      revision,
      cancel() {
        if (!pending.delete(revision)) return;
        controller.abort();
        // Wait for the replacement effect before releasing an older result.
        queueMicrotask(publish);
      },
    };
  }
  return { loadDirectory, invalidate };
}
