import { deleteClientCookie } from "@/lib/cookie.client";

// The workspace bearer lives only in this page. In particular, neither a
// password token left by an upgrade nor another tab can identify the operator.
let token: string | null = null;
export const SESSION_ENDED = "artex:session-ended";

export function getToken(): string | null {
  return token;
}

export function setToken(value: string): void {
  token = value;
}

export function clearSession(): void {
  if (!token) return;
  token = null;
  window.dispatchEvent(new Event(SESSION_ENDED));
}

export function discardLegacyLogin(): void {
  try {
    localStorage.removeItem("artex_token");
    deleteClientCookie("artex_token");
  } catch {
    // Storage may be disabled. Neither value is read by this client.
  }
}
