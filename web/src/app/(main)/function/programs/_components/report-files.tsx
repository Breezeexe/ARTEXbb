"use client";

import { useCallback, useId, useLayoutEffect, useRef, useState } from "react";

import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { ApiError, getToken } from "@/lib/api-fetch";
import type { ProgramReport } from "@/lib/program-reports";
import { ownsReportRoute } from "@/lib/program-route";
import { type ReportAttachment, reportFilesApi } from "@/lib/report-files";

function downloadFile(blob: Blob, filename: string) {
  const link = document.createElement("a");
  const url = URL.createObjectURL(blob);
  link.href = url;
  link.download = filename;
  try {
    document.body.append(link);
    link.click();
  } finally {
    link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  }
}

function fileError(code: number) {
  switch (code) {
    case 400:
      return t("Choose a non-empty image, video or document with a valid name.");
    case 401:
      return t("Unauthorized");
    case 403:
      return t("Denied");
    case 404:
      return t("Report or attachment not found.");
    case 409:
      return t("The report changed. Copy any unsaved edits and reopen the report.");
    case 413:
      return t("The file exceeds the 32 MiB limit.");
    default:
      return t("Report file request failed.");
  }
}

type ReportFilesProps = { report: ProgramReport; routeId?: number; dirty: boolean; blocked: boolean };

export function ReportFiles({ report, routeId, dirty, blocked }: ReportFilesProps) {
  const { company_id, id } = report;
  const fieldId = useId();
  const [files, setFiles] = useState<ReportAttachment[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<number | null>(null);
  const [copy, setCopy] = useState<{ revision: number; ok: boolean } | null>(null);
  const pending = useRef<AbortController | null>(null);

  const run = useCallback(
    <T,>(load: (signal: AbortSignal) => Promise<T>, apply: (data: T) => void) => {
      if (pending.current || !ownsReportRoute(company_id, routeId)) return;
      const controller = new AbortController();
      const session = getToken();
      pending.current = controller;
      setBusy(true);
      setError(null);
      const current = () => !controller.signal.aborted && ownsReportRoute(company_id, routeId);
      void load(controller.signal)
        .then((data) => {
          if (current() && session === getToken()) apply(data);
        })
        .catch((cause: unknown) => {
          if (current() && !(cause instanceof DOMException && cause.name === "AbortError")) {
            setError(cause instanceof ApiError ? cause.status : 0);
          }
        })
        .finally(() => {
          if (pending.current === controller) {
            pending.current = null;
            if (current()) setBusy(false);
          }
        });
    },
    [company_id, routeId],
  );

  const loadFiles = useCallback(
    () => run((signal) => reportFilesApi.list({ company_id, id }, signal), setFiles),
    [company_id, id, run],
  );

  useLayoutEffect(() => {
    loadFiles();
    return () => {
      pending.current?.abort();
      pending.current = null;
    };
  }, [loadFiles]);

  const denied = blocked || error === 401 || error === 403;
  const locked = denied || busy;
  const copyResult = copy?.revision === report.revision ? copy : null;

  async function copyMarkdown() {
    if (denied || !ownsReportRoute(company_id, routeId) || !getToken()) return;
    setCopy(null);
    const revision = report.revision;
    try {
      await navigator.clipboard.writeText(report.markdown);
      setCopy({ revision, ok: true });
    } catch {
      setCopy({ revision, ok: false });
    }
  }

  return (
    <div aria-busy={busy} className="space-y-3 border-t pt-3">
      <div className="flex flex-wrap gap-2">
        <Button type="button" variant="outline" disabled={denied} onClick={() => void copyMarkdown()}>
          {t("Copy Markdown")}
        </Button>
        <Button
          type="button"
          variant="outline"
          disabled={locked}
          onClick={() =>
            run(
              (signal) => reportFilesApi.downloadMarkdown(report, signal),
              (blob) => downloadFile(blob, `report-${id}.md`),
            )
          }
        >
          {t("Download Markdown")}
        </Button>
      </div>
      {dirty && (
        <p className="text-muted-foreground text-sm">{t("Exports use the saved Markdown, not unsaved changes.")}</p>
      )}
      {copyResult?.ok && <p role="status">{t("Markdown copied.")}</p>}
      {copyResult?.ok === false && <p role="alert">{t("Could not copy Markdown to the clipboard.")}</p>}
      {error !== null && <p role="alert">{fileError(error)}</p>}
      <section aria-labelledby={`${fieldId}-heading`} className="space-y-2">
        <h3 id={`${fieldId}-heading`} className="font-medium">
          {t("Attachments")}
        </h3>
        <div className="flex flex-col items-start gap-1">
          <label htmlFor={fieldId}>{t("Attach file")}</label>
          <input
            id={fieldId}
            type="file"
            accept="image/*,video/*,.txt,.md,.pdf,.csv,.log,.json,.doc,.docx,.odt,.xls,.xlsx,.ods,.ppt,.pptx,.rtf"
            aria-describedby={`${fieldId}-limit`}
            disabled={locked || files === null}
            className="max-w-full rounded border p-1 text-sm file:me-2 file:rounded file:bg-muted file:px-2 file:py-1 file:text-foreground disabled:opacity-50"
            onChange={(event) => {
              const input = event.currentTarget;
              const file = input.files?.[0];
              input.value = "";
              if (!file || locked || files === null) return;
              run(
                (signal) => reportFilesApi.attach(report, file, signal),
                (saved) => setFiles((current) => [...(current ?? []).filter(({ id }) => id !== saved.id), saved]),
              );
            }}
          />
          <p id={`${fieldId}-limit`} className="text-muted-foreground text-sm">
            {t("Images, videos and documents. Up to 32 MiB per file.")}
          </p>
        </div>
        {files?.length === 0 && <p className="text-muted-foreground text-sm">{t("No attachments yet.")}</p>}
        {!!files?.length && (
          <ul className="space-y-2">
            {files.map((file) => (
              <li key={file.id} className="flex flex-wrap items-center gap-2">
                <span className="break-all">{file.filename}</span>
                <Button
                  type="button"
                  variant="outline"
                  disabled={locked}
                  aria-label={t("Download {filename}", { filename: file.filename })}
                  onClick={() =>
                    run(
                      (signal) => reportFilesApi.downloadAttachment(report, file, signal),
                      (blob) => downloadFile(blob, file.filename),
                    )
                  }
                >
                  {t("Download")}
                </Button>
              </li>
            ))}
          </ul>
        )}
      </section>
      {files === null && !locked && (
        <Button type="button" variant="outline" onClick={loadFiles}>
          {t("Reload attachments")}
        </Button>
      )}
    </div>
  );
}
