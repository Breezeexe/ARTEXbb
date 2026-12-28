"use client";

import { useEffect, useState, useSyncExternalStore } from "react";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader } from "@/components/ui/card";
import { t } from "@/i18n";

import { canRun, createCodexAccount } from "../_state/codex-account";

const connectionLabel = {
  loading: t("Checking connection…"),
  signed_out: t("Signed out"),
  signing_in: t("Sign-in pending"),
  connected: t("Connected"),
  expired: t("Sign in again"),
  unavailable: t("Codex unavailable"),
};

const accessLabel = {
  available: t("Available"),
  unavailable: t("Unavailable"),
  unknown: t("Unknown"),
};

export function CodexAccount() {
  const [store] = useState(createCodexAccount);
  const account = useSyncExternalStore(store.subscribe, store.read, store.read);
  const pending = account.state === "signing_in";
  const connected = account.state === "connected";

  useEffect(() => {
    void store.refresh();
    const onFocus = () => void store.refresh();
    window.addEventListener("focus", onFocus);
    return () => {
      window.removeEventListener("focus", onFocus);
      store.stop();
    };
  }, [store]);

  useEffect(() => {
    if (!pending && !connected) return;
    const poll = window.setInterval(
      () => {
        if (!document.hidden) void store.refresh();
      },
      pending ? 2_500 : 15_000,
    );
    return () => window.clearInterval(poll);
  }, [store, pending, connected]);

  return (
    <Card>
      <CardHeader>
        <h2 className="font-medium text-base">{t("Codex account")}</h2>
        <CardDescription>
          {t("Sign in through OpenAI. This connection is separate from local documents and other model providers.")}
        </CardDescription>
      </CardHeader>
      <CardContent className="grid gap-3">
        <div className="flex flex-wrap gap-2" role="status">
          <Badge variant="outline">{connectionLabel[account.state]}</Badge>
          <Badge variant="outline">
            {t("Daybreak access for the default Codex model: {status}", { status: accessLabel[account.daybreak] })}
          </Badge>
        </div>

        {account.userCode && (
          <p>
            <a
              className="text-primary underline underline-offset-4"
              href="https://auth.openai.com/codex/device"
              rel="noopener noreferrer"
              target="_blank"
            >
              {t("Open the official device sign-in page")}
            </a>{" "}
            {t("and enter this one-time code:")} <code className="font-semibold">{account.userCode}</code>
          </p>
        )}

        {account.failed && (
          <p role="alert">{t("The Codex action did not complete. Check the connection and try again.")}</p>
        )}

        {account.state === "unavailable" && (
          <p className="text-muted-foreground">
            {t("Check that Codex CLI is installed on the server and that device-code sign-in is enabled in ChatGPT.")}
          </p>
        )}

        <div className="flex flex-wrap gap-2">
          {canRun({ ...account, busy: null }, "login") && (
            <Button disabled={!!account.busy} onClick={() => void store.run("login")} size="sm">
              {account.busy === "login" ? t("Starting sign-in…") : t("Sign in with ChatGPT")}
            </Button>
          )}
          {pending && (
            <Button
              disabled={!canRun(account, "cancel")}
              onClick={() => void store.run("cancel")}
              size="sm"
              variant="outline"
            >
              {t("Cancel sign-in")}
            </Button>
          )}
          {canRun({ ...account, busy: null }, "logout") && (
            <Button
              disabled={!canRun(account, "logout")}
              onClick={() => void store.run("logout")}
              size="sm"
              variant="outline"
            >
              {t("Sign out")}
            </Button>
          )}
          <Button
            disabled={account.state === "loading" || !!account.busy}
            onClick={() => void store.refresh()}
            size="sm"
            variant="outline"
          >
            {t("Check connection")}
          </Button>
        </div>

        <div className="grid gap-2 border-t pt-3">
          <p className="text-muted-foreground">
            {t("The standard test sends only a fixed arithmetic question: 2 + 2.")}
          </p>
          <div className="flex flex-wrap gap-2">
            <Button
              disabled={!canRun(account, "test")}
              onClick={() => void store.run("test")}
              size="sm"
              variant="outline"
            >
              {account.busy === "test" ? t("Running standard test…") : t("Run standard test")}
            </Button>
            <Button disabled size="sm" variant="outline">
              {t("Run Daybreak test")}
            </Button>
          </div>
          <p className="text-muted-foreground">
            {t(
              "Daybreak testing is disabled: Codex does not report which mode it applied. No other mode will be used in its place.",
            )}
          </p>
          {account.answer && (
            <p className="whitespace-pre-wrap break-words" role="status">
              {t("Codex standard reply: {answer}", { answer: account.answer })}
            </p>
          )}
        </div>
      </CardContent>
    </Card>
  );
}
