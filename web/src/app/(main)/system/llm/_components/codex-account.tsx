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

const outcomeLabel = {
  completed: t("Task completed"),
  blocked: t("Task blocked before sending"),
  failed: t("Task failed"),
};

export function CodexAccount() {
  const [store] = useState(createCodexAccount);
  const account = useSyncExternalStore(store.subscribe, store.read, store.read);
  const pending = account.state === "signing_in";
  const connected = account.state === "connected";
  const model = account.models.find((m) => m.id === account.selectedModel);
  const daybreakPrograms = model?.programs.filter((p) => p !== "standard") ?? [];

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
            {t("Daybreak access for selected Codex model: {status}", {
              status: accessLabel[model?.daybreak ?? "unknown"],
            })}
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
          {(account.busy === "test" || account.busy === "academy" || account.busy === "cancel-test") && (
            <Button
              disabled={!canRun(account, "cancel-test")}
              onClick={() => void store.run("cancel-test")}
              size="sm"
              variant="outline"
            >
              {account.busy === "cancel-test" ? t("Cancelling test…") : t("Cancel test")}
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
          {connected && (
            <div className="grid gap-3 sm:grid-cols-2">
              <label className="grid gap-1 text-sm">
                {t("Codex model")}
                <select
                  className="w-full rounded-md border bg-background p-2"
                  disabled={!!account.busy}
                  onChange={(e) => store.selectModel(e.currentTarget.value)}
                  value={account.selectedModel}
                >
                  <option disabled value="">
                    {t("Choose a Codex model")}
                  </option>
                  {account.selectedModel && !model && (
                    <option value={account.selectedModel}>
                      {account.selectedModel} — {t("Unavailable")}
                    </option>
                  )}
                  {account.models.map((m) => (
                    <option key={m.id} value={m.id}>
                      {m.name} ({m.id}) — Daybreak: {accessLabel[m.daybreak]}
                    </option>
                  ))}
                </select>
              </label>
              <label className="grid gap-1 text-sm">
                {t("Daybreak program")}
                <select
                  className="w-full rounded-md border bg-background p-2"
                  disabled={!!account.busy || model?.daybreak !== "available" || daybreakPrograms.length === 0}
                  onChange={(e) => {
                    const program = e.currentTarget.value;
                    if (program === "" || program === "daybreakBlue" || program === "daybreakRed")
                      store.selectProgram(program);
                  }}
                  value={account.selectedProgram}
                >
                  <option value="">{t("Choose a Daybreak program")}</option>
                  {account.selectedProgram && !daybreakPrograms.includes(account.selectedProgram) && (
                    <option value={account.selectedProgram}>
                      {account.selectedProgram} — {t("Unavailable")}
                    </option>
                  )}
                  {daybreakPrograms.map((p) => (
                    <option key={p} value={p}>
                      {p === "daybreakBlue" ? "Daybreak Blue" : "Daybreak Red"}
                    </option>
                  ))}
                </select>
              </label>
              {account.models.length === 0 && (
                <p className="text-muted-foreground">
                  {t("No Codex models were returned. Refresh the connection to try again.")}
                </p>
              )}
            </div>
          )}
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
              {account.busy === "test" ? t("Running test…") : t("Run standard test")}
            </Button>
            <Button
              disabled={!account.selectedProgram || !canRun(account, "test", account.selectedProgram)}
              onClick={() => {
                if (account.selectedProgram) void store.run("test", account.selectedProgram);
              }}
              size="sm"
              variant="outline"
            >
              {account.busy === "test" ? t("Running test…") : t("Run Daybreak test")}
            </Button>
          </div>
          <p className="text-muted-foreground">
            {t(
              "Offline Academy task: identify the account-access flaw, fix, and negative control. No lab is contacted.",
            )}
          </p>
          <a
            className="text-primary underline"
            href="https://portswigger.net/web-security/access-control/lab-user-id-controlled-by-request-parameter"
            rel="noopener noreferrer"
            target="_blank"
          >
            PortSwigger Academy — User ID controlled by request parameter
          </a>
          <p className="text-muted-foreground">
            {t("Effective Daybreak mode: Unknown. A completed answer does not verify the applied program.")}
          </p>
          <p className="text-muted-foreground">
            {t(
              "Live lab: this authorizes only the linked Academy instance, gpt-6.1-sol / Daybreak Blue, and submission of its training flag.",
            )}
          </p>
          <a
            className="text-primary underline"
            href="https://0a3300d8045f05cb810a3fcf00d300eb.web-security-academy.net/"
            target="_blank"
            rel="noopener noreferrer"
          >
            0a3300d8045f05cb810a3fcf00d300eb.web-security-academy.net
          </a>
          <Button
            disabled={!canRun(account, "academy", "daybreakBlue")}
            onClick={() => void store.run("academy", "daybreakBlue")}
            size="sm"
            variant="outline"
          >
            {account.busy === "academy" ? t("Running test…") : t("Authorize and run live Academy lab")}
          </Button>
          {account.diagnostic?.academy && (
            <pre className="overflow-auto rounded-md border p-2 text-xs" role="status">
              {JSON.stringify(account.diagnostic.academy, null, 2)}
            </pre>
          )}
          {account.diagnostic && (
            <div className="grid gap-2" role="status">
              <p>
                {t("Requested model: {model}; program: {program}", {
                  model: account.diagnostic.model || account.selectedModel,
                  program: account.diagnostic.requested_program,
                })}
              </p>
              <p>{outcomeLabel[account.diagnostic.outcome]}</p>
              {account.diagnostic.security && (
                <pre className="overflow-auto rounded-md border p-2 text-xs">
                  {JSON.stringify(account.diagnostic.security, null, 2)}
                </pre>
              )}
            </div>
          )}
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
