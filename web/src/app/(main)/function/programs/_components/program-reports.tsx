"use client";

import { useCallback, useId, useLayoutEffect, useReducer, useRef, useState } from "react";

import { Markdown } from "@/components/markdown";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { ApiError } from "@/lib/api-fetch";
import { NAVIGATION_EVENT } from "@/lib/navigation";
import {
  type ProgramReport,
  type ReportSummary,
  type ReportTemplateSelection,
  type ReportTemplateSettings,
  reportApi,
} from "@/lib/program-reports";
import { ownsReportRoute, selectProgram } from "@/lib/program-route";

import { ReportFiles } from "./report-files";
import { ReportTemplates } from "./report-templates";

function statusLabel(status: ReportSummary["status"]) {
  return status === "ready" ? t("Ready") : t("Draft");
}

function failureMessage(status: number, editingTemplate: boolean) {
  switch (status) {
    case 401:
      return t("Unauthorized");
    case 403:
      return t("Denied");
    case 404:
      return t("Program or report not found.");
    case 409:
      return editingTemplate
        ? t("The template settings changed. Copy any unsaved edits and reopen the template settings.")
        : t("The report changed. Copy any unsaved edits and reopen the report.");
    case 413:
      return t("The request exceeds the 2 MiB limit.");
    default:
      return t("Report request failed.");
  }
}

type ReportPanelProps = { companyId: number; reportId?: number; onDirtyChange: (dirty: boolean) => void };

export function ProgramReports(props: ReportPanelProps) {
  const [visibility, setVisibility] = useState<"initial" | "open" | "closed">("initial");
  const panelId = useId();
  const open = visibility === "open";
  const [visit, endVisit] = useReducer((current: number) => current + 1, 0);
  const panel = <ReportsPanel key={visit} {...props} onLeave={endVisit} />;
  if (props.reportId !== undefined) {
    return (
      <section className="space-y-3">
        <h2 className="font-semibold text-base">
          {t("Report")} #{props.reportId}
        </h2>
        {panel}
      </section>
    );
  }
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
          {panel}
        </div>
      )}
    </section>
  );
}

function ReportsPanel({ companyId, reportId, onDirtyChange, onLeave }: ReportPanelProps & { onLeave: () => void }) {
  const fieldId = useId();
  const fullPaste = useRef<string | undefined>(undefined);
  const [rows, setRows] = useState<ReportSummary[] | null>(null);
  const [report, setReport] = useState<ProgramReport | null>(null);
  const [filesEpoch, setFilesEpoch] = useState(0);
  const [markdown, setMarkdown] = useState<string | null>(null);
  const [template, setTemplate] = useState<{
    settings: ReportTemplateSettings;
    selection: ReportTemplateSelection;
  } | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<number | null>(null);
  const request = useRef<AbortController | null>(null);

  const run = useCallback(
    <T,>(load: (signal: AbortSignal) => Promise<T>, apply: (result: T) => void) => {
      if (request.current || !ownsReportRoute(companyId, reportId)) return;
      const controller = new AbortController();
      request.current = controller;
      setBusy(true);
      setError(null);
      const current = () => !controller.signal.aborted && ownsReportRoute(companyId, reportId);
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
    [companyId, reportId],
  );

  const accept = useCallback((result: ProgramReport) => {
    const { id, company_id, revision, status, markdown } = result;
    const summary = { id, company_id, revision, status };
    setRows((current) =>
      current?.some((row) => row.id === id)
        ? current.map((row) => (row.id === id ? summary : row))
        : [summary, ...(current ?? [])],
    );
    setReport(result);
    setMarkdown(markdown);
  }, []);

  const load = useCallback(() => {
    if (reportId === undefined) run((signal) => reportApi.list(companyId, signal), setRows);
    else run((signal) => reportApi.get(companyId, reportId, signal), accept);
  }, [accept, companyId, reportId, run]);

  useLayoutEffect(() => {
    // History may visit A → B → A before React renders. Retire A's request
    // immediately and remount on return even if the final IDs are identical.
    function onNavigate() {
      if (ownsReportRoute(companyId, reportId)) return;
      request.current?.abort();
      onLeave();
    }
    window.addEventListener(NAVIGATION_EVENT, onNavigate);
    window.addEventListener("popstate", onNavigate);
    load();
    return () => {
      window.removeEventListener(NAVIGATION_EVENT, onNavigate);
      window.removeEventListener("popstate", onNavigate);
      request.current?.abort();
      request.current = null;
    };
  }, [companyId, reportId, load, onLeave]);

  const reportDirty = report !== null && markdown !== null && markdown !== report.markdown;
  const templateDirty =
    !!template &&
    (template.selection.selected !== template.settings.selected ||
      template.selection.custom !== template.settings.custom);
  const dirty = reportDirty || templateDirty;
  useLayoutEffect(() => {
    if (!dirty) return;
    onDirtyChange(true);
    return () => onDirtyChange(false);
  }, [dirty, onDirtyChange]);
  const denied = error === 401 || error === 403;
  const locked = busy || denied;
  const writesBlocked = locked || error === 404 || error === 409;

  return (
    <div aria-busy={busy} className="space-y-3 rounded-lg border p-4">
      {error !== null && <p role="alert">{failureMessage(error, template !== null)}</p>}
      {busy && rows === null && <p role="status">{t("Loading…")}</p>}
      {rows === null && !locked && (
        <Button variant="outline" onClick={load}>
          {t("Reload")}
        </Button>
      )}
      {reportId === undefined && rows !== null && template === null && (
        <>
          <div className="flex flex-wrap gap-2">
            <Button
              variant="outline"
              disabled={locked || dirty}
              onClick={() =>
                run(
                  (signal) => reportApi.templates(companyId, signal),
                  (settings) => {
                    setReport(null);
                    setMarkdown(null);
                    setTemplate({ settings, selection: { selected: settings.selected, custom: settings.custom } });
                  },
                )
              }
            >
              {t("Report templates")}
            </Button>
            <Button
              variant="outline"
              disabled={locked || dirty}
              onClick={() => run((signal) => reportApi.list(companyId, signal), setRows)}
            >
              {t("Refresh reports")}
            </Button>
          </div>
          {rows.length === 0 && <p className="text-muted-foreground">{t("No report yet")}</p>}
          <ul className="space-y-2">
            {rows.map((row) => (
              <li key={row.id} className="flex items-center gap-2">
                <Button
                  variant="outline"
                  disabled={locked || dirty}
                  onClick={() =>
                    run(
                      (signal) => reportApi.get(companyId, row.id, signal),
                      (opened) => {
                        accept(opened);
                        setFilesEpoch((epoch) => epoch + 1);
                      },
                    )
                  }
                >
                  {t("Open report #{id}", { id: row.id })}
                </Button>
                <span>{statusLabel(row.status)}</span>
              </li>
            ))}
          </ul>
        </>
      )}
      {template !== null && (
        <ReportTemplates
          settings={template.settings}
          selection={template.selection}
          dirty={templateDirty}
          locked={locked}
          writesBlocked={writesBlocked}
          onChange={(selection) => setTemplate({ ...template, selection })}
          onSave={() =>
            run(
              (signal) => reportApi.saveTemplates(template.settings, template.selection, signal),
              () => setTemplate(null),
            )
          }
          onCancel={() => {
            setTemplate(null);
            setError(null);
          }}
        />
      )}
      {report !== null && markdown !== null && (
        <div className="space-y-3 border-t pt-3">
          <p role="status">{reportDirty ? t("Unsaved changes") : statusLabel(report.status)}</p>
          <div className="grid gap-4 lg:grid-cols-2">
            <div className="min-w-0 space-y-2">
              <label className="block font-medium" htmlFor={fieldId}>
                {t("Report text (Markdown)")}
              </label>
              <Textarea
                id={fieldId}
                className="min-h-60 font-mono"
                name="markdown"
                value={markdown}
                spellCheck={false}
                onPaste={(event) => {
                  if (locked) return;
                  // Keep native paste/undo, but retain the original line endings
                  // if the clipboard replaced the entire visible document.
                  const { value, selectionStart, selectionEnd } = event.currentTarget;
                  fullPaste.current =
                    selectionStart === 0 && selectionEnd === value.length
                      ? event.clipboardData.getData("text/plain")
                      : undefined;
                  // A line-ending-only replacement leaves the textarea's LF
                  // value unchanged, so React may never deliver onChange.
                  if (fullPaste.current && fullPaste.current.replace(/\r\n?/g, "\n") === value) {
                    event.preventDefault();
                    setMarkdown(fullPaste.current);
                    fullPaste.current = undefined;
                  }
                }}
                onChange={(event) => {
                  const value = event.currentTarget.value;
                  const pasted = fullPaste.current;
                  fullPaste.current = undefined;
                  // Preserve explicit clipboard bytes. For ordinary typing,
                  // undoing an edit restores the exact reviewed text.
                  const original = pasted ?? report?.markdown;
                  setMarkdown(original?.replace(/\r\n?/g, "\n") === value ? original : value);
                }}
                readOnly={locked}
              />
            </div>
            <section aria-labelledby={`${fieldId}-preview`} className="min-w-0 space-y-2">
              <h3 id={`${fieldId}-preview`} className="font-medium">
                {t("Preview")}
              </h3>
              <div className="max-h-[45vh] min-h-60 overflow-auto rounded-lg border bg-muted/20 p-3 [&_h1]:font-semibold [&_h1]:text-xl [&_h2]:font-semibold [&_h2]:text-lg [&_h3]:font-semibold">
                <Markdown text={markdown} semanticHeadings allowLocalImages={false} />
              </div>
            </section>
          </div>
          <div className="flex flex-wrap gap-2">
            <Button
              disabled={writesBlocked}
              onClick={() => {
                if (writesBlocked) return;
                run((signal) => reportApi.save(report, markdown, signal), accept);
              }}
            >
              {t("Save")}
            </Button>
            {report.status === "draft" && (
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
                if (reportId !== undefined) return selectProgram(companyId);
                setReport(null);
                setMarkdown(null);
                setError(null);
              }}
            >
              {t("Cancel")}
            </Button>
          </div>
          <ReportFiles
            key={`${report.company_id}/${report.id}/${filesEpoch}`}
            report={report}
            routeId={reportId}
            dirty={reportDirty}
            blocked={locked}
          />
        </div>
      )}
    </div>
  );
}
