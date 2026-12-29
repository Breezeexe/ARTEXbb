"use client";

import { useCallback, useId, useLayoutEffect, useState } from "react";

import { Button } from "@/components/ui/button";
import { FieldLabel } from "@/components/ui/field";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { t } from "@/i18n";
import { type ProgramReport, type ReportRevision, type ReportRevisionSummary, reportApi } from "@/lib/program-reports";

import { TextDiff } from "./text-diff";
import { useReportRequest } from "./use-report-request";

type Selection = { from: number; to: number };
type Comparison = { before: ReportRevision | null; after: ReportRevision | null };

async function compare(
  report: ProgramReport,
  revisions: ReportRevisionSummary[],
  { from, to }: Selection,
  signal: AbortSignal,
): Promise<Comparison> {
  const read = (revision: number) => {
    const source = revisions.find((item) => item.revision === revision);
    return source ? reportApi.revision(report, source, signal) : Promise.resolve(null);
  };
  const first = read(from);
  const [before, after] = await Promise.all([first, from === to ? first : read(to)]);
  return { before, after };
}

export function ReportHistory({
  report,
  routeId,
  saving,
  canRestore,
  errorMessage,
  onConflict,
  onRestore,
  onCancel,
}: {
  report: ProgramReport;
  routeId?: number;
  saving: boolean;
  canRestore: boolean;
  errorMessage: (status: number) => string;
  onConflict: () => void;
  onRestore: (source: ReportRevision) => void;
  onCancel: () => void;
}) {
  const id = useId();
  const [revisions, setRevisions] = useState<ReportRevisionSummary[] | null>(null);
  const [selection, setSelection] = useState<Selection | null>(null);
  const [comparison, setComparison] = useState<Comparison | null>(null);
  const { run, busy, error } = useReportRequest(report.company_id, routeId);
  const stale = error === 409;
  useLayoutEffect(() => {
    if (stale) onConflict();
  }, [stale, onConflict]);

  const load = useCallback(() => {
    run(
      async (signal) => {
        const revisions = await reportApi.revisions(report, signal);
        const previous = revisions[0];
        if (!previous) return { revisions, selection: null, comparison: null };
        const selection = { from: previous.revision, to: report.revision };
        return { revisions, selection, comparison: await compare(report, revisions, selection, signal) };
      },
      (result) => {
        setRevisions(result.revisions);
        setSelection(result.selection);
        setComparison(result.comparison);
      },
    );
  }, [report, run]);
  useLayoutEffect(load, [load]);

  function select(next: Selection) {
    if (!revisions || busy || saving || stale) return;
    setSelection(next);
    setComparison(null);
    run((signal) => compare(report, revisions, next, signal), setComparison);
  }

  const options = [report.revision, ...(revisions?.map(({ revision }) => revision) ?? [])].map((revision) => (
    <NativeSelectOption value={revision} key={revision}>
      #{revision}
      {revision === report.revision && ` · ${t("Current")}`}
    </NativeSelectOption>
  ));
  const source = comparison?.before;
  const before = source?.markdown ?? report.markdown;
  const after = comparison?.after?.markdown ?? report.markdown;

  return (
    <section
      aria-labelledby={`${id}-heading`}
      aria-busy={busy || saving}
      className="min-w-0 space-y-3 rounded-lg border p-3"
    >
      <h3 id={`${id}-heading`} className="font-medium">
        {t("Revision history")}
      </h3>
      {busy && <p role="status">{t("Loading…")}</p>}
      {error !== null && !stale && <p role="alert">{errorMessage(error)}</p>}
      {revisions?.length === 0 && <p className="text-muted-foreground">{t("No earlier revisions.")}</p>}
      {selection && (
        <div className="flex flex-wrap gap-4">
          <div className="space-y-1">
            <FieldLabel htmlFor={`${id}-from`}>{t("From revision")}</FieldLabel>
            <NativeSelect
              id={`${id}-from`}
              value={selection.from}
              disabled={busy || saving || stale}
              onChange={(event) => select({ ...selection, from: Number(event.target.value) })}
            >
              {options}
            </NativeSelect>
          </div>
          <div className="space-y-1">
            <FieldLabel htmlFor={`${id}-to`}>{t("To revision")}</FieldLabel>
            <NativeSelect
              id={`${id}-to`}
              value={selection.to}
              disabled={busy || saving || stale}
              onChange={(event) => select({ ...selection, to: Number(event.target.value) })}
            >
              {options}
            </NativeSelect>
          </div>
        </div>
      )}
      {comparison && (
        <div className="max-h-96 overflow-auto text-sm">
          {before === after && <p role="status">{t("No differences.")}</p>}
          <TextDiff key={`${selection?.from}/${selection?.to}`} before={before} after={after} />
        </div>
      )}
      <div className="flex flex-wrap gap-2">
        {source && (
          <Button type="button" variant="outline" disabled={!canRestore || busy} onClick={() => onRestore(source)}>
            {t("Restore revision #{revision}", { revision: source.revision })}
          </Button>
        )}
        {error !== null && !stale && error !== 401 && error !== 403 && (
          <Button
            type="button"
            variant="outline"
            disabled={busy || saving}
            onClick={() => (selection ? select(selection) : load())}
          >
            {t("Reload")}
          </Button>
        )}
        <Button type="button" variant="ghost" disabled={saving} onClick={onCancel}>
          {t("Cancel")}
        </Button>
      </div>
    </section>
  );
}
