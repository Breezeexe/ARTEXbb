"use client";

import { useState } from "react";

import { SquareIcon } from "lucide-react";

import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { Spinner } from "@/components/ui/spinner";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { isTaskStopped, isTerminalTaskStatus } from "@/lib/status";
import type { Task } from "@/lib/types";

export function TaskStopControl({
  task,
  onStopped,
}: {
  task: Pick<Task, "id" | "status" | "stop_reason" | "stop_cleanup_pending">;
  onStopped: (id: string, status: Task["status"]) => void;
}) {
  const [request, setRequest] = useState<"idle" | "pending" | "unconfirmed">("idle");
  const needsCleanup = isTaskStopped(task) && task.stop_cleanup_pending;
  if (isTaskStopped(task) && !needsCleanup) return null;

  async function stop() {
    if (request === "pending") return;
    setRequest("pending");
    try {
      const result = await api.controlTask(task.id, "stop");
      if (
        result.id === task.id &&
        isTerminalTaskStatus(result.status) &&
        result.stop_reason === "operator_stop" &&
        result.queued === false &&
        result.paused === false
      ) {
        onStopped(task.id, result.status);
        setRequest("idle");
      } else {
        setRequest("unconfirmed");
      }
    } catch {
      setRequest("unconfirmed");
    }
  }

  return (
    <AlertDialog>
      <AlertDialogTrigger asChild>
        <Button size="sm" variant="destructive" disabled={request === "pending"}>
          {request === "pending" ? <Spinner data-icon="inline-start" /> : <SquareIcon data-icon="inline-start" />}
          {needsCleanup ? t("Retry stop") : t("Stop")}
        </Button>
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t("Stop task #{id}?", { id: task.id })}</AlertDialogTitle>
          <AlertDialogDescription>
            {t("No new actions or retries will start. This task cannot resume. Saved results and files are kept.")}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>{t("Cancel")}</AlertDialogCancel>
          <AlertDialogAction variant="destructive" onClick={() => void stop()}>
            {t("Confirm stop")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
      {request === "unconfirmed" && (
        <span role="alert" className="text-destructive text-xs">
          {t("Stop was not confirmed. Check the task status before retrying.")}
        </span>
      )}
    </AlertDialog>
  );
}

export function TaskStopNotice({ task }: { task: Pick<Task, "status" | "stop_reason" | "stop_cleanup_pending"> }) {
  if (!isTaskStopped(task)) return null;
  return (
    <p role="status" className="text-muted-foreground text-xs">
      <strong className="font-medium text-foreground">
        {task.status !== "stopped"
          ? t("External actions stopped by operator")
          : task.stop_reason === "operator_stop"
            ? t("Stopped by operator")
            : t("Stopped")}
      </strong>
      {" · "}
      {task.stop_cleanup_pending && <>{t("New actions are blocked. Process cleanup is unconfirmed.")} </>}
      {t("Saved results are kept; unrecorded outcomes are unknown.")}
    </p>
  );
}
