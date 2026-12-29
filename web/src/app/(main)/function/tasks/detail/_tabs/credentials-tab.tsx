"use client";

import * as React from "react";

import { PlusIcon, TrashIcon } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { setVisibleInterval } from "@/lib/polling";

import { credentialsTabReducer, initialCredentialsTabState } from "../_state/credentials-tab.reducer";

// Key by task so navigating to a different task immediately clears the form
// and cannot render even a single frame of the former task's results.
export function CredentialsTab({ taskId }: { taskId: string }) {
  return <TaskCredentials key={taskId} taskId={taskId} />;
}

function TaskCredentials({ taskId }: { taskId: string }) {
  const [state, dispatch] = React.useReducer(credentialsTabReducer, initialCredentialsTabState);
  const { items, error, form } = state;
  const adding = state.requests.add.pending;
  const { domain, username, password, note } = form;
  const lifetime = React.useRef<AbortController | null>(null);
  const latestLoad = React.useRef(0);

  const load = React.useCallback(
    async (signal: AbortSignal) => {
      const version = ++latestLoad.current;
      try {
        const items = await api.taskCredentials(taskId, signal);
        if (!signal.aborted && version === latestLoad.current) {
          dispatch({ type: "listLoaded", taskId, items });
        }
      } catch {
        if (!signal.aborted && version === latestLoad.current) dispatch({ type: "failed", operation: "load" });
      }
    },
    [taskId],
  );

  React.useEffect(() => {
    const controller = new AbortController();
    lifetime.current = controller;
    void load(controller.signal);
    const stop = setVisibleInterval(() => load(controller.signal), 15000);
    return () => {
      stop();
      controller.abort();
      lifetime.current = null;
    };
  }, [load]);

  async function add() {
    const signal = lifetime.current?.signal;
    if (!signal || signal.aborted || adding || !domain.trim() || !username.trim()) return;
    dispatch({ type: "request/started", key: "add" });
    try {
      await api.addTaskCredential(
        taskId,
        {
          domain: domain.trim(),
          username: username.trim(),
          password,
          note: note.trim(),
        },
        signal,
      );
      if (!signal.aborted) void load(signal);
    } catch {
      if (!signal.aborted) dispatch({ type: "failed", operation: "add" });
    } finally {
      if (!signal.aborted) dispatch({ type: "request/finished", key: "add" });
    }
  }

  async function remove(id: number) {
    const signal = lifetime.current?.signal;
    if (!signal || signal.aborted) return;
    try {
      await api.deleteTaskCredential(taskId, id, signal);
      if (!signal.aborted) void load(signal);
    } catch {
      if (!signal.aborted) dispatch({ type: "failed", operation: "remove" });
    }
  }

  const failureMessages = {
    load: t("Failed to load"),
    add: t("Failed to save"),
    remove: t("Delete failed"),
  };
  return (
    <Card>
      <CardHeader>
        <CardTitle>{t("Test accounts")}</CardTitle>
        <CardDescription>
          {t(
            "Saving a test account does not sign the agent in. Previously agent-recorded accounts are shown for history only.",
          )}
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {error ? (
          <p role="alert" className="text-destructive text-sm">
            {failureMessages[error]}
          </p>
        ) : null}
        {items === null ? (
          <Skeleton className="h-24 w-full" />
        ) : items.length === 0 ? (
          <Empty>
            <EmptyHeader>
              <EmptyTitle>{t("No test accounts")}</EmptyTitle>
              <EmptyDescription>{t("Add a test account below or when creating a task.")}</EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : (
          <div className="flex flex-col divide-y">
            {items.map((c) => (
              <div key={c.id} className="flex flex-wrap items-center gap-2 py-2.5">
                <code className="font-medium text-sm">#{c.id}</code>
                <Badge variant={c.source === "agent" ? "secondary" : "outline"}>
                  {c.source === "agent" ? t("Historical (agent-recorded)") : t("declared")}
                </Badge>
                <div className="ms-auto flex items-center gap-1">
                  <code className="max-w-40 truncate rounded bg-muted px-2 py-0.5 text-sm">
                    {c.has_password ? t("stored, hidden") : t("Not supplied")}
                  </code>
                  <Button
                    size="icon"
                    variant="ghost"
                    className="size-7"
                    aria-label={t("Delete credential")}
                    onClick={() => remove(c.id)}
                  >
                    <TrashIcon />
                  </Button>
                </div>
              </div>
            ))}
          </div>
        )}
        <fieldset disabled={adding} className="grid gap-2 sm:grid-cols-[1fr_1fr_1fr_auto]">
          <Input
            placeholder={t("domain (e.g. target.example.com)")}
            value={domain}
            onChange={(e) => dispatch({ type: "formFieldChanged", patch: { domain: e.target.value } })}
          />
          <Input
            placeholder={t("email or username")}
            value={username}
            onChange={(e) => dispatch({ type: "formFieldChanged", patch: { username: e.target.value } })}
          />
          <Input
            placeholder={t("Password")}
            type="password"
            autoComplete="new-password"
            value={password}
            onChange={(e) => dispatch({ type: "formFieldChanged", patch: { password: e.target.value } })}
          />
          <Button variant="outline" disabled={adding || !domain.trim() || !username.trim()} onClick={add}>
            <PlusIcon /> {t("Add")}
          </Button>
          <Input
            className="sm:col-span-4"
            placeholder={t("note (optional, e.g. program alias account)")}
            value={note}
            onChange={(e) => dispatch({ type: "formFieldChanged", patch: { note: e.target.value } })}
          />
        </fieldset>
      </CardContent>
    </Card>
  );
}
