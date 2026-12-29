"use client";

import { useCallback, useId, useLayoutEffect, useReducer, useState } from "react";

import { Markdown } from "@/components/markdown";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import {
  type ProgramReport,
  type ReportSummary,
  type ReportTemplateSelection,
  type ReportTemplateSettings,
  reportApi,
} from "@/lib/program-reports";
import { programsHref, selectProgram } from "@/lib/program-route";

import { ReportFiles } from "./report-files";
import { ReportHistory } from "./report-history";
import { ReportProposal } from "./report-proposal";
import { ReportTemplates } from "./report-templates";
import { useMarkdownTextarea } from "./use-markdown-textarea";
import { useReportRequest } from "./use-report-request";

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
  const [rows, setRows] = useState<ReportSummary[] | null>(null);
  const [report, setReport] = useState<ProgramReport | null>(null);
  const [openEpoch, setOpenEpoch] = useState(0);
  const [markdown, setMarkdown] = useState<string | null>(null);
  const [historyOpen, setHistoryOpen] = useState(false);
  const [template, setTemplate] = useState<{
    settings: ReportTemplateSettings;
    selection: ReportTemplateSelection;
  } | null>(null);
  const { busy, error, setError, run } = useReportRequest(companyId, reportId, onLeave);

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
    setHistoryOpen(false);
  }, []);

  const load = useCallback(() => {
    if (reportId === undefined) run((signal) => reportApi.list(companyId, signal), setRows);
    else run((signal) => reportApi.get(companyId, reportId, signal), accept);
  }, [accept, companyId, reportId, run]);

  useLayoutEffect(load, [load]);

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
  const editingLocked = locked || historyOpen;
  const markdownField = useMarkdownTextarea(report?.markdown, setMarkdown, editingLocked);
  const stale = error === 409;
  const writesBlocked = locked || error === 404 || stale;
  const historyConflict = useCallback(() => setError(409), [setError]);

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
              disabled={editingLocked || dirty}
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
              disabled={editingLocked || dirty || stale}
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
                  disabled={editingLocked || dirty}
                  onClick={() =>
                    run(
                      (signal) => reportApi.get(companyId, row.id, signal),
                      (opened) => {
                        accept(opened);
                        setOpenEpoch((epoch) => epoch + 1);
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
          {report.policy_version_id !== null && (
            <a
              className="text-muted-foreground text-sm underline"
              href={programsHref(report.company_id, report.policy_version_id)}
              target="_blank"
              rel="noopener noreferrer"
            >
              {t("View rules at creation")}
            </a>
          )}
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
                {...markdownField}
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
              disabled={writesBlocked || historyOpen}
              onClick={() => {
                if (writesBlocked || historyOpen) return;
                run((signal) => reportApi.save(report, markdown, signal), accept);
              }}
            >
              {t("Save")}
            </Button>
            {report.status === "draft" && (
              <Button
                variant="outline"
                disabled={writesBlocked || dirty || historyOpen}
                onClick={() => {
                  if (!writesBlocked && !dirty && !historyOpen)
                    run((signal) => reportApi.markReady(report, signal), accept);
                }}
              >
                {t("Mark ready")}
              </Button>
            )}
            <Button
              type="button"
              variant="outline"
              disabled={locked || dirty || stale}
              aria-expanded={historyOpen}
              onClick={() => setHistoryOpen(!historyOpen)}
            >
              {t("Revision history")}
            </Button>
            {!historyOpen && (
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
            )}
          </div>
          {historyOpen && (
            <ReportHistory
              report={report}
              routeId={reportId}
              saving={busy}
              canRestore={!writesBlocked && !dirty}
              errorMessage={(status) => failureMessage(status, false)}
              onConflict={historyConflict}
              onRestore={(source) => {
                if (!writesBlocked && !dirty) run((signal) => reportApi.restore(report, source, signal), accept);
              }}
              onCancel={() => setHistoryOpen(false)}
            />
          )}
          {report.proposal && !reportDirty && !historyOpen && (
            <ReportProposal
              key={`${openEpoch}/${report.revision}/${report.proposal.id}`}
              current={report.markdown}
              proposed={report.proposal.markdown}
              blocked={writesBlocked}
              onDecide={(decision) => {
                if (!writesBlocked) run((signal) => reportApi.decideProposal(report, decision, signal), accept);
              }}
            />
          )}
          <ReportFiles
            key={`${report.company_id}/${report.id}/${openEpoch}`}
            report={report}
            routeId={reportId}
            dirty={reportDirty}
            blocked={editingLocked}
          />
        </div>
      )}
    </div>
  );
}
