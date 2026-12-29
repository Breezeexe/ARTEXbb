"use client";

import { useLayoutEffect, useMemo, useState } from "react";

import { diffArrays } from "diff";

import { Button } from "@/components/ui/button";
import { t } from "@/i18n";

function lines(text: string) {
  // Keep the separator on the line: CRLF, LF, CR and a missing final break are distinct edits.
  return text.match(/[^\r\n]*(?:\r\n|[\r\n])|[^\r\n]+/g) ?? [];
}

type LineChange = { value: string[]; added?: boolean; removed?: boolean };
type Anchor = { left: number; right: number; previous?: Anchor };

// For large rewrites pair equal lines by occurrence, then keep the longest
// increasing sequence of pairs. One moved line must not mask a shared block.
function largeChanges(before: string[], after: string[]): LineChange[] {
  const positions = new Map<string, number[]>();
  for (let i = after.length - 1; i >= 0; i--) {
    const matches = positions.get(after[i]);
    if (matches) matches.push(i);
    else positions.set(after[i], [i]);
  }
  // tails[k] ends a chain of k + 1 pairs at the earliest possible right index.
  const tails: Anchor[] = [];
  for (let i = 0; i < before.length; i++) {
    const j = positions.get(before[i])?.pop();
    if (j === undefined) continue;
    let low = 0;
    let high = tails.length;
    while (low < high) {
      const mid = Math.floor((low + high) / 2);
      if (tails[mid].right < j) low = mid + 1;
      else high = mid;
    }
    tails[low] = { left: i, right: j, previous: tails[low - 1] };
  }
  const chain: Anchor[] = [];
  for (let anchor = tails.at(-1); anchor; anchor = anchor.previous) chain.push(anchor);

  const changes: LineChange[] = [];
  let left = 0;
  let right = 0;
  function appendGap(endLeft: number, endRight: number) {
    if (left < endLeft) changes.push({ removed: true, value: before.slice(left, endLeft) });
    if (right < endRight) changes.push({ added: true, value: after.slice(right, endRight) });
  }
  for (const anchor of chain.reverse()) {
    appendGap(anchor.left, anchor.right);
    const last = changes.at(-1);
    if (!last || last.added || last.removed) changes.push({ value: [before[anchor.left]] });
    else last.value.push(before[anchor.left]);
    left = anchor.left + 1;
    right = anchor.right + 1;
  }
  appendGap(before.length, after.length);
  return changes;
}

const blocksPerPage = 1000;

export function TextDiff({
  before,
  after,
  onCompleteChange,
}: {
  before: string;
  after: string;
  onCompleteChange?: (complete: boolean) => void;
}) {
  const { changes, approximate } = useMemo(() => {
    const left = lines(before);
    const right = lines(after);
    const exact = diffArrays(left, right, { maxEditLength: 1000 });
    return { changes: exact ?? largeChanges(left, right), approximate: !exact };
  }, [before, after]);
  const [limit, setLimit] = useState(blocksPerPage);
  const complete = changes.length <= limit;
  useLayoutEffect(() => onCompleteChange?.(complete), [complete, onCompleteChange]);
  let offset = 0;
  return (
    <pre className="whitespace-pre-wrap break-words font-mono text-xs leading-5">
      {approximate && (
        <span className="mb-2 block font-sans text-muted-foreground">
          {t("Large comparison: repeated lines may not align exactly.")}
        </span>
      )}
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
      {!complete && (
        <Button type="button" variant="outline" size="sm" onClick={() => setLimit(limit + blocksPerPage)}>
          {t("Load more")}
        </Button>
      )}
    </pre>
  );
}
