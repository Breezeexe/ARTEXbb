"use client";

import { useId, useLayoutEffect, useMemo, useState } from "react";

import { diffArrays } from "diff";

import { Button } from "@/components/ui/button";
import { FieldError, FieldLabel } from "@/components/ui/field";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { t } from "@/i18n";
import { documentApi, documentError, type ProgramDocument } from "@/lib/program-documents";
import { ownsDocumentRoute } from "@/lib/program-route";

import { startRequest } from "../policy-state";

function lines(text: string) {
  // Keep the separator on the line: CRLF, LF, CR and a missing final break are distinct edits.
  return text.match(/[^\r\n]*(?:\r\n|[\r\n])|[^\r\n]+/g) ?? [];
}

type LineChange = { value: string[]; added?: boolean; removed?: boolean };

function lineChanges(before: string[], after: string[]): LineChange[] {
  const exact = diffArrays(before, after, { maxEditLength: 1000 });
  if (exact) return exact;

  // For large rewrites, match common lines in order without an unbounded
  // shortest-edit search. Each position is consumed at most once.
  const positions = new Map<string, number[]>();
  for (let i = after.length - 1; i >= 0; i--) {
    const matches = positions.get(after[i]);
    if (matches) matches.push(i);
    else positions.set(after[i], [i]);
  }
  const changes: LineChange[] = [];
  let left = 0;
  let right = 0;
  function appendGap(endLeft: number, endRight: number) {
    if (left < endLeft) changes.push({ removed: true, value: before.slice(left, endLeft) });
    if (right < endRight) changes.push({ added: true, value: after.slice(right, endRight) });
  }
  for (let i = 0; i < before.length; i++) {
    const matches = positions.get(before[i]);
    if (!matches) continue;
    let j = matches.pop();
    while (j !== undefined && j < right) j = matches.pop();
    if (j === undefined) continue;
    appendGap(i, j);
    left = i + 1;
    right = j + 1;
    while (left < before.length && before[left] === after[right]) {
      left++;
      right++;
    }
    changes.push({ value: before.slice(i, left) });
    i = left - 1;
  }
  appendGap(before.length, after.length);
  return changes;
}

const blocksPerPage = 1000;

function TextDiff({ before, after }: { before: string; after: string }) {
  const changes = useMemo(() => lineChanges(lines(before), lines(after)), [before, after]);
  const [limit, setLimit] = useState(blocksPerPage);
  let offset = 0;
  return (
    <pre className="whitespace-pre-wrap break-words font-mono text-xs leading-5">
      {changes.slice(0, limit).map(({ added, removed, value }) => {
        const text = value.join("");
        offset += text.length;
        if (!added && !removed)
          return (
            <span key={offset} className="block ps-6 text-muted-foreground">
              {text}
            </span>
          );
        const Tag = added ? "ins" : "del";
        const visible = text.replace(/\r\n|[\r\n]/g, (end) => {
          if (end === "\r\n") return "␍␊\n";
          return end === "\r" ? "␍\n" : "␊\n";
        });
        return (
          <Tag
            key={offset}
            className={added ? "flex bg-emerald-500/10 no-underline" : "flex bg-destructive/10 no-underline"}
          >
            <span className="w-6 shrink-0 select-none text-center font-bold">{added ? "+" : "−"}</span>
            <span className="min-w-0">{visible}</span>
          </Tag>
        );
      })}
      {changes.length > limit && (
        <Button type="button" variant="outline" size="sm" onClick={() => setLimit(limit + blocksPerPage)}>
          {t("Load more")}
        </Button>
      )}
    </pre>
  );
}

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
