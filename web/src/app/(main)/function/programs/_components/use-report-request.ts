import { useCallback, useLayoutEffect, useRef, useState } from "react";

import { ApiError, getToken } from "@/lib/api-fetch";
import { NAVIGATION_EVENT } from "@/lib/navigation";
import { ownsReportRoute } from "@/lib/program-route";

// Text and files run independently but must retire requests on the same navigation.
export function useReportRequest(companyId: number, reportId?: number, onLeave?: () => void) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<number | null>(null);
  const request = useRef<AbortController | null>(null);

  const run = useCallback(
    function runRequest<T>(load: (signal: AbortSignal) => Promise<T>, apply: (result: T) => void | Promise<void>) {
      if (request.current || !ownsReportRoute(companyId, reportId)) return;
      const controller = new AbortController();
      const session = getToken();
      request.current = controller;
      setBusy(true);
      setError(null);
      const current = () => !controller.signal.aborted && ownsReportRoute(companyId, reportId);
      void load(controller.signal)
        .then((result) => {
          if (current() && session === getToken()) return apply(result);
        })
        .catch((cause: unknown) => {
          if (current() && !(cause instanceof DOMException && cause.name === "AbortError")) {
            setError(cause instanceof ApiError ? cause.status : 0);
          }
        })
        .finally(() => {
          if (request.current === controller) {
            request.current = null;
            if (current()) setBusy(false);
          }
        });
    },
    [companyId, reportId],
  );

  useLayoutEffect(() => {
    // History may visit A → B → A before React renders. Retire A's request
    // immediately and remount on return even if the final IDs are identical.
    function onNavigate() {
      if (ownsReportRoute(companyId, reportId)) return;
      request.current?.abort();
      onLeave?.();
    }
    window.addEventListener(NAVIGATION_EVENT, onNavigate);
    window.addEventListener("popstate", onNavigate);
    return () => {
      window.removeEventListener(NAVIGATION_EVENT, onNavigate);
      window.removeEventListener("popstate", onNavigate);
      request.current?.abort();
      request.current = null;
    };
  }, [companyId, reportId, onLeave]);

  return { busy, error, setError, run };
}
