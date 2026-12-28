import { t } from "@/i18n";
import { clearSession, getToken } from "@/lib/auth";

export { getToken };

// ApiError is what http() throws for a non-2xx response: the message is the
// server's {error} (or "METHOD path: status"), and status lets callers tell
// failures apart.
export class ApiError extends Error {
  status: number;
  constructor(message: string, status: number) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

// ForbiddenError is thrown for a 403: the session is valid but may not do this.
// It is an ApiError with status 403, so existing status checks keep working,
// and its message is ready to show in a toast.
export class ForbiddenError extends ApiError {
  constructor(message: string) {
    super(message, 403);
    this.name = "ForbiddenError";
  }
}

// errorMessage returns the server's {error} text, or fallback for an empty or
// non-JSON error response.
export async function errorMessage(r: Response, fallback: string): Promise<string> {
  try {
    const payload = (await r.json()) as { error?: unknown };
    if (typeof payload.error === "string" && payload.error.trim()) return payload.error.trim();
  } catch {
    // Keep the fallback.
  }
  return fallback;
}

// Do not replay a failed operation, even after a new workspace session opens.
export async function apiFetch(path: string, init?: RequestInit, isCurrent?: () => boolean): Promise<Response> {
  const token = path === "/auth/workspace" ? null : getToken();
  const r = await fetch(`/api${path}`, {
    ...init,
    credentials: "same-origin",
    redirect: "error",
    headers: {
      ...(token ? { Authorization: `Bearer ${token}` } : {}),
      ...(init?.headers as Record<string, string> | undefined),
    },
  });
  if (r.status === 401) {
    // A canceled request or a response from an earlier session must not
    // tear down the newly opened workspace.
    if (init?.signal?.aborted || token !== getToken() || (isCurrent && !isCurrent())) {
      throw new DOMException("Canceled", "AbortError");
    }
    clearSession();
    if (isCurrent) throw new ApiError(t("Unauthorized"), 401);
    throw new Error(t("Unauthorized"));
  }
  if (r.status === 403) {
    throw new ForbiddenError(await errorMessage(r, `${init?.method ?? "GET"} ${path}: ${r.status}`));
  }
  return r;
}
