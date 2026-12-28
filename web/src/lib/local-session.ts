import { http } from "@/lib/api";
import { auth, clearSession } from "@/lib/auth";
import { MOCK } from "@/lib/mock/enabled";

export type SessionState = "ready" | "redirecting" | "unavailable";

export async function restoreLocalSession(signal: AbortSignal): Promise<SessionState> {
  if (MOCK) return "ready";
  const token = auth.getToken();
  if (!token) {
    clearSession();
    return "redirecting";
  }
  try {
    const user = await http<{ id: number; username: string }>("/me", {
      cache: "no-store",
      signal: AbortSignal.any([signal, AbortSignal.timeout(10_000)]),
    });
    if (!Number.isSafeInteger(user?.id) || user.id <= 0 || !user.username?.trim()) return "unavailable";
    return auth.getToken() === token ? "ready" : "unavailable";
  } catch {
    // apiFetch already clears the session and navigates to /login on 401.
    // A temporary outage must not sign the operator out.
    return auth.getToken() ? "unavailable" : "redirecting";
  }
}
