import { http } from "@/lib/api";
import { discardLegacyLogin, setToken } from "@/lib/auth";
import { MOCK } from "@/lib/mock/enabled";

export type SessionState = "ready" | "unavailable";

export async function openVerifiedWorkspaceSession(signal: AbortSignal): Promise<SessionState> {
  if (MOCK) return "ready";
  discardLegacyLogin();
  const options = { cache: "no-store", signal: AbortSignal.any([signal, AbortSignal.timeout(10_000)]) } as const;
  try {
    const session = await http<{ token: string }>("/auth/workspace", { ...options, method: "POST", body: "{}" });
    if (options.signal.aborted || typeof session?.token !== "string" || !session.token.trim()) return "unavailable";
    // Verify the candidate before making it available to queries or streams.
    const user = await http<{ id: number; username: string; auth_method: string }>("/me", {
      ...options,
      headers: { Authorization: `Bearer ${session.token}` },
    });
    if (
      options.signal.aborted ||
      user?.auth_method !== "local_workspace" ||
      !Number.isSafeInteger(user.id) ||
      user.id <= 0 ||
      !user.username?.trim()
    )
      return "unavailable";
    setToken(session.token);
    return "ready";
  } catch {
    return "unavailable";
  }
}
