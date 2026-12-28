"use client";

import { useLayoutEffect, useState } from "react";

import Link from "next/link";

import { Button } from "@/components/ui/button";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { t } from "@/i18n";
import { type ReportCatalog, reportApi } from "@/lib/program-reports";
import { programsHref } from "@/lib/program-route";

export default function ReportsPage() {
  const [catalog, setCatalog] = useState<ReportCatalog | null>(null);
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const [program, setProgram] = useState("");
  const [status, setStatus] = useState("");

  useLayoutEffect(() => {
    void attempt;
    const controller = new AbortController();
    setFailed(false);
    setCatalog(null);
    void reportApi.catalog(controller.signal).then(
      (data) => {
        if (!controller.signal.aborted) setCatalog(data);
      },
      () => {
        if (!controller.signal.aborted) setFailed(true);
      },
    );
    return () => controller.abort();
  }, [attempt]);

  // Filtering never changes the active program or supplies an owner for a link.
  const rows = catalog?.reports.filter(
    (row) => (!program || String(row.company_id) === program) && (!status || row.status === status),
  );
  return (
    <div className="space-y-5 text-sm [overflow-wrap:anywhere]">
      <h1 className="font-semibold text-xl tracking-tight">{t("Reports")}</h1>
      {failed && (
        <div className="flex items-center gap-3">
          <p role="alert">{t("Report request failed.")}</p>
          <Button variant="outline" onClick={() => setAttempt((n) => n + 1)}>
            {t("Reload")}
          </Button>
        </div>
      )}
      {!failed && !catalog && <p role="status">{t("Loading…")}</p>}
      {catalog && rows && (
        <>
          <div className="flex flex-wrap items-center gap-2">
            <NativeSelect
              className="max-w-full sm:max-w-sm"
              aria-label={t("Program")}
              value={program}
              onChange={(event) => setProgram(event.currentTarget.value)}
            >
              <NativeSelectOption value="">{t("All programs")}</NativeSelectOption>
              {Array.from(catalog.programs, ([id, name]) => (
                <NativeSelectOption key={id} value={id}>
                  {name} · #{id}
                </NativeSelectOption>
              ))}
            </NativeSelect>
            <NativeSelect
              aria-label={t("Status")}
              value={status}
              onChange={(event) => setStatus(event.currentTarget.value)}
            >
              <NativeSelectOption value="">{t("All statuses")}</NativeSelectOption>
              <NativeSelectOption value="draft">{t("Draft")}</NativeSelectOption>
              <NativeSelectOption value="ready">{t("Ready")}</NativeSelectOption>
            </NativeSelect>
            <Button
              variant="ghost"
              disabled={!program && !status}
              onClick={() => {
                setProgram("");
                setStatus("");
              }}
            >
              {t("Clear filters")}
            </Button>
          </div>
          {rows.length === 0 ? (
            <p role="status" className="rounded-lg border border-dashed p-6 text-center text-muted-foreground">
              {catalog.reports.length ? t("No results found.") : t("No report yet")}
            </p>
          ) : (
            <ul className="divide-y rounded-lg border">
              {rows.map((row) => (
                <li key={row.id} className="flex flex-wrap items-center gap-3 p-3">
                  <Button asChild variant="outline">
                    <Link prefetch={false} href={`${programsHref(row.company_id)}&report=${row.id}`}>
                      {t("Open report #{id}", { id: row.id })}
                    </Link>
                  </Button>
                  <span className="min-w-0 flex-1">
                    {catalog.programs.get(row.company_id)} · #{row.company_id}
                  </span>
                  <span className="rounded-md bg-muted px-2 py-1 font-medium text-xs">
                    {row.status === "ready" ? t("Ready") : t("Draft")}
                  </span>
                </li>
              ))}
            </ul>
          )}
        </>
      )}
    </div>
  );
}
