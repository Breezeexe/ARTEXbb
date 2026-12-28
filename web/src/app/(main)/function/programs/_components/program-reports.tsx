"use client";

import { useCallback, useId, useLayoutEffect, useRef, useState } from "react";

import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { ApiError } from "@/lib/api-fetch";
import { type ProgramReport, type ReportSummary, reportApi } from "@/lib/program-reports";
import { currentProgramRoute } from "@/lib/program-route";

function statusLabel(status: ReportSummary["status"]) {
  return status === "ready" ? t("Ready") : t("Draft");
}

function failureMessage(status: number) {
  switch (status) {
    case 401:
      return t("Unauthorized");
    case 403:
      return t("Denied");
    case 404:
      return t("Program or report not found.");
    case 409:
      return t("The report changed. Copy any unsaved edits and reopen the report.");
    case 413:
      return t("The request exceeds the 2 MiB limit.");
    default:
      return t("Report request failed.");
  }
}

export function ProgramReports({ companyId }: { companyId: number }) {
  const [visibility, setVisibility] = useState<"initial" | "open" | "closed">("initial");
  const panelId = useId();
  const open = visibility === "open";
  return (
    <section className="space-y-3">
      <Button
        variant="outline"
        aria-expanded={open}
        aria-controls={visibility === "initial" ? undefined : panelId}
        onClick={() => setVisibility(open ? "closed" : "open")}
      >
        {t("Program reports")}
      </Button>
      {visibility !== "initial" && (
        <div id={panelId} hidden={!open}>
          <ReportsPanel companyId={companyId} />
        </div>
      )}
    </section>
  );
}

function ReportsPanel({ companyId }: { companyId: number }) {
  const fieldId = useId();
  const [rows, setRows] = useState<ReportSummary[] | null>(null);
  const [report, setReport] = useState<ProgramReport | null>(null);
  const [text, setText] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<number | null>(null);
  const request = useRef<AbortController | null>(null);

  const run = useCallback(
    <T,>(load: (signal: AbortSignal) => Promise<T>, apply: (result: T) => void) => {
      if (request.current || currentProgramRoute()?.companyId !== companyId) return;
      const controller = new AbortController();
      request.current = controller;
      setBusy(true);
      setError(null);
      const current = () => !controller.signal.aborted && currentProgramRoute()?.companyId === companyId;
      void load(controller.signal)
        .then((result) => {
          if (current()) apply(result);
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
    [companyId],
  );

  useLayoutEffect(() => {
    run((signal) => reportApi.list(companyId, signal), setRows);
    return () => {
      request.current?.abort();
      request.current = null;
    };
  }, [companyId, run]);

  function accept(result: ProgramReport) {
    const { id, company_id, revision, status, markdown } = result;
    const summary = { id, company_id, revision, status };
    setRows((current) =>
      current?.some((row) => row.id === id)
        ? current.map((row) => (row.id === id ? summary : row))
        : [summary, ...(current ?? [])],
    );
    setReport(result);
    setText(markdown);
  }

  // Textareas normalize stored CR/LF sequences to LF. An identical visible
  // document must save the original bytes and keep its existing readiness.
  const markdown = report && text === report.markdown.replace(/\r\n?/g, "\n") ? report.markdown : text;
  const dirty = markdown !== null && markdown !== (report?.markdown ?? "");
  const denied = error === 401 || error === 403;
  const locked = busy || denied;
  const writesBlocked = locked || error === 404 || error === 409;

  return (
    <div aria-busy={busy} className="space-y-3 rounded-lg border p-4">
      {error !== null && <p role="alert">{failureMessage(error)}</p>}
      {busy && rows === null && <p role="status">{t("Loading…")}</p>}
      {rows === null && !locked && (
        <Button variant="outline" onClick={() => run((signal) => reportApi.list(companyId, signal), setRows)}>
          {t("Reload")}
        </Button>
      )}
      {rows !== null && (
        <>
          <Button
            disabled={locked || dirty}
            onClick={() => {
              setReport(null);
              setText("");
              setError(null);
            }}
          >
            {t("New report")}
          </Button>
          {rows.length === 0 && <p className="text-muted-foreground">{t("No report yet")}</p>}
          <ul className="space-y-2">
            {rows.map((row) => (
              <li key={row.id} className="flex items-center gap-2">
                <Button
                  variant="outline"
                  disabled={locked || dirty}
                  onClick={() => run((signal) => reportApi.get(companyId, row.id, signal), accept)}
                >
                  {t("Open report #{id}", { id: row.id })}
                </Button>
                <span>{statusLabel(row.status)}</span>
              </li>
            ))}
          </ul>
        </>
      )}
      {text !== null && (
        <div className="space-y-3 border-t pt-3">
          {(report || dirty) && (
            <p role="status">{dirty ? t("Unsaved changes") : report && statusLabel(report.status)}</p>
          )}
          <label htmlFor={fieldId}>{t("Report text (Markdown)")}</label>
          <Textarea
            id={fieldId}
            className="min-h-36 font-mono"
            name="markdown"
            value={text}
            onChange={(event) => setText(event.currentTarget.value)}
            readOnly={locked}
          />
          <div className="flex flex-wrap gap-2">
            <Button
              disabled={writesBlocked || markdown === null}
              onClick={() => {
                if (writesBlocked || markdown === null) return;
                run(
                  (signal) =>
                    report ? reportApi.save(report, markdown, signal) : reportApi.create(companyId, markdown, signal),
                  accept,
                );
              }}
            >
              {t("Save")}
            </Button>
            {report?.status === "draft" && (
              <Button
                variant="outline"
                disabled={writesBlocked || dirty}
                onClick={() => {
                  if (!writesBlocked && !dirty) run((signal) => reportApi.markReady(report, signal), accept);
                }}
              >
                {t("Mark ready")}
              </Button>
            )}
            <Button
              variant="ghost"
              disabled={locked}
              onClick={() => {
                setReport(null);
                setText(null);
                setError(null);
              }}
            >
              {t("Cancel")}
            </Button>
          </div>
        </div>
      )}
    </div>
  );
}
