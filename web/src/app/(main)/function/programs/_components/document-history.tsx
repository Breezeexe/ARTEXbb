"use client";

import { useId, useLayoutEffect, useState } from "react";

import { Button } from "@/components/ui/button";
import { FieldError, FieldLabel } from "@/components/ui/field";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { t } from "@/i18n";
import { documentApi, documentError, type ProgramDocument } from "@/lib/program-documents";
import { ownsDocumentRoute } from "@/lib/program-route";

import { startRequest } from "../policy-state";
import { TextDiff } from "./text-diff";

type Comparison = { before: ProgramDocument; after: ProgramDocument } | { error: string };

export function DocumentHistory({
  current,
  onRestore,
  visit,
}: {
  current: ProgramDocument;
  onRestore: (source: ProgramDocument) => void;
  visit: AbortSignal;
}) {
  const id = useId();
  const [from, setFrom] = useState(current.revision - 1);
  const [to, setTo] = useState(current.revision);
  const [comparison, setComparison] = useState<Comparison | null>(null);

  useLayoutEffect(() => {
    setComparison(null);
    function show(result: Comparison) {
      if (!visit.aborted && ownsDocumentRoute(current.company_id, current.id)) setComparison(result);
    }
    return startRequest(
      async (request) => {
        const signal = AbortSignal.any([visit, request]);
        const first = documentApi.revision(current, from, signal);
        const second = from === to ? first : documentApi.revision(current, to, signal);
        const [before, after] = await Promise.all([first, second]);
        return { before, after };
      },
      show,
      (error) => show({ error: documentError(error) }),
    );
  }, [current, from, to, visit]);

  // Saves and restores only append, so the head supplies the complete range.
  const options = Array.from({ length: current.revision }, (_, index) => {
    const revision = current.revision - index;
    return (
      <NativeSelectOption value={revision} key={revision}>
        #{revision}
        {index === 0 && ` · ${t("Current")}`}
      </NativeSelectOption>
    );
  });

  return (
    <div className="min-w-0 space-y-3 rounded-lg border p-3">
      <div className="flex flex-wrap gap-4">
        <div className="space-y-1">
          <FieldLabel htmlFor={`${id}-from`}>{t("From revision")}</FieldLabel>
          <NativeSelect id={`${id}-from`} value={from} onChange={(event) => setFrom(Number(event.target.value))}>
            {options}
          </NativeSelect>
        </div>
        <div className="space-y-1">
          <FieldLabel htmlFor={`${id}-to`}>{t("To revision")}</FieldLabel>
          <NativeSelect id={`${id}-to`} value={to} onChange={(event) => setTo(Number(event.target.value))}>
            {options}
          </NativeSelect>
        </div>
      </div>
      {!comparison && <p role="status">{t("Loading…")}</p>}
      {comparison && "error" in comparison && <FieldError>{comparison.error}</FieldError>}
      {comparison && "before" in comparison && (
        <div className="max-h-96 space-y-2 overflow-auto text-sm">
          {comparison.before.title === comparison.after.title &&
            comparison.before.markdown === comparison.after.markdown && <p role="status">{t("No differences.")}</p>}
          <h3 className="font-medium">{t("Title")}</h3>
          <TextDiff before={comparison.before.title} after={comparison.after.title} />
          <h3 className="font-medium">{t("Markdown")}</h3>
          <TextDiff before={comparison.before.markdown} after={comparison.after.markdown} />
        </div>
      )}
      {comparison && "before" in comparison && comparison.before.revision < current.revision && (
        <Button type="button" variant="outline" onClick={() => onRestore(comparison.before)}>
          {t("Restore revision #{revision}", { revision: comparison.before.revision })}
        </Button>
      )}
    </div>
  );
}
