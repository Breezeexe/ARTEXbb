"use client";

import { useEffect, useState, useSyncExternalStore } from "react";

import { Badge } from "@/components/ui/badge";
import { t } from "@/i18n";
import { setVisibleInterval } from "@/lib/polling";

import { createCodexAccount } from "../_state/codex-account";

const accountLabel = t("Codex · ChatGPT");

const connectionLabel = {
  loading: t("Checking connection…"),
  signed_out: t("Signed out"),
  signing_in: t("Sign-in pending"),
  connected: t("Connected"),
  expired: t("Sign in again"),
  unavailable: t("Codex unavailable"),
};

export const accessLabel = {
  available: t("Available"),
  unavailable: t("Unavailable"),
  unknown: t("Unknown"),
};

// Other tabs need to discard in-flight reads, not receive the new account.
// Only the local API can establish the replacement status.
function syncAccountViews(store: ReturnType<typeof createCodexAccount>) {
  if (typeof BroadcastChannel === "undefined") return;
  const channel = new BroadcastChannel("artex:codex-account-changed");
  channel.onmessage = () => {
    // Drop old entitlements immediately. A pending sign-in, however, can
    // only get its one-time code from the original login response.
    if (store.read().state === "connected") store.stop();
    void store.refreshFromPeer();
  };
  let previous = store.read();
  const unsubscribe = store.subscribe(() => {
    const next = store.read();
    const action = previous.busy;
    const authActionAcknowledged =
      (action === "login" && (next.state === "signing_in" || next.state === "connected")) ||
      ((action === "logout" || action === "cancel") && next.state === "signed_out");
    const replaced =
      previous.state === "connected" && next.state === "connected" && previous.revision !== next.revision;
    // The first read in a newly opened tab can be the first to observe expiry.
    const disconnected =
      (next.state === "expired" && previous.state !== "expired") ||
      (next.state === "signed_out" && previous.state === "connected");
    if (authActionAcknowledged || replaced || disconnected) channel.postMessage(null);
    previous = next;
  });
  return () => {
    unsubscribe();
    channel.close();
  };
}

// Each mounted view has its own reads. No Codex data is cached in the
// workspace session, and loading the workspace never waits for this hook.
export function useCodexAccount() {
  const [store] = useState(createCodexAccount);
  const account = useSyncExternalStore(store.subscribe, store.read, store.read);

  useEffect(() => {
    const stopSync = syncAccountViews(store);
    void store.refresh();
    const onFocus = () => void store.refresh();
    window.addEventListener("focus", onFocus);
    return () => {
      window.removeEventListener("focus", onFocus);
      stopSync?.();
      store.stop();
    };
  }, [store]);

  useEffect(() => {
    if (account.state === "signed_out" || account.state === "expired" || account.state === "loading") return;
    return setVisibleInterval(store.poll, account.state === "signing_in" ? 2_500 : 15_000);
  }, [store, account.state]);

  return { store, account };
}

type StatusProps = {
  state: keyof typeof connectionLabel;
  defaultAccess: keyof typeof accessLabel;
  selectedAccess?: keyof typeof accessLabel;
};

export function CodexStatus({ state, defaultAccess, selectedAccess }: StatusProps) {
  const status = accessLabel[state === "connected" ? (selectedAccess ?? defaultAccess) : "unknown"];
  return (
    <div className="flex flex-wrap gap-2" role="status" aria-label={accountLabel}>
      <Badge variant="outline">{connectionLabel[state]}</Badge>
      <Badge className="h-auto max-w-full whitespace-normal" variant="outline">
        {selectedAccess === undefined
          ? t("Daybreak access for the default Codex model: {status}", { status })
          : t("Daybreak access for selected Codex model: {status}", { status })}
      </Badge>
    </div>
  );
}

export function DashboardCodexStatus() {
  const { account } = useCodexAccount();
  return (
    <div className="grid gap-2 rounded-lg border bg-muted/20 px-3 py-2">
      <h3 className="font-medium text-xs">{accountLabel}</h3>
      <CodexStatus state={account.state} defaultAccess={account.daybreak} />
    </div>
  );
}
