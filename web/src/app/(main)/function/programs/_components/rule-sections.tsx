"use client";

import { useId, useMemo, useState } from "react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import type { RuleItem, RuleProposal } from "@/lib/program-policy";

const kinds = ["scope", "exclusion", "prohibition", "condition", "clarification"] as const;

const titles = {
  scope: t("Program scope"),
  exclusion: t("Exclusions"),
  prohibition: t("Prohibitions"),
  condition: t("Conditions"),
  clarification: t("Needs clarification"),
};

export function RuleIssues({ issues }: { issues: RuleProposal["ambiguities"] }) {
  if (!issues.length) return null;
  const conflicts = issues.filter((item) => item.code === "conflict").map((item) => item.line);
  const unclear = issues.filter((item) => item.code === "unclear").map((item) => item.line);
  return (
    <div role="status" className="space-y-1 rounded-md border border-destructive/40 p-3 text-sm">
      {issues.some((item) => item.code === "missing_scope") && <p>{t("Program scope not found.")}</p>}
      {conflicts.length > 0 && <p>{t("Conflicting rules on lines: {lines}", { lines: conflicts.join(", ") })}</p>}
      {unclear.length > 0 && <p>{t("Unclear rules on lines: {lines}", { lines: unclear.join(", ") })}</p>}
      <p>{t("You can save a draft. Resolve these issues before approval.")}</p>
    </div>
  );
}

function CategorySelect({
  id,
  value,
  onChange,
}: {
  id: string;
  value: RuleItem["kind"];
  onChange: (kind: RuleItem["kind"]) => void;
}) {
  return (
    <NativeSelect
      id={id}
      value={value}
      onChange={(event) => {
        const next = kinds.find((kind) => kind === event.currentTarget.value);
        if (next) onChange(next);
      }}
    >
      {kinds.map((kind) => (
        <NativeSelectOption key={kind} value={kind}>
          {titles[kind]}
        </NativeSelectOption>
      ))}
    </NativeSelect>
  );
}

function SourceQuote({ line, quote }: { line: number; quote: string | undefined }) {
  return (
    <div className="space-y-1">
      <p className="text-muted-foreground text-xs">{t("Source line {line}", { line })}</p>
      <blockquote dir="auto" className="whitespace-pre-wrap rounded-md bg-muted p-2 text-sm [overflow-wrap:anywhere]">
        {quote ?? t("The cited line is unavailable.")}
      </blockquote>
    </div>
  );
}

function RuleRow({
  item,
  number,
  quote,
  update,
}: {
  item: RuleItem;
  number: number;
  quote: string | undefined;
  update?: (patch: Partial<RuleItem>) => void;
}) {
  const id = useId();
  return (
    <li className="space-y-2 rounded-md border p-3">
      {update && !item.rejected ? (
        <div className="space-y-1">
          <label className="text-sm" htmlFor={`${id}-text`}>
            {t("Rule text, item {number}", { number })}
          </label>
          <Textarea
            id={`${id}-text`}
            dir="auto"
            rows={2}
            value={item.text}
            onChange={(event) => update({ text: event.currentTarget.value })}
            autoComplete="off"
            spellCheck={false}
          />
        </div>
      ) : (
        <p dir="auto" className="whitespace-pre-wrap [overflow-wrap:anywhere]">
          {item.text}
        </p>
      )}
      <SourceQuote line={item.line} quote={quote} />
      {item.rejected && <p className="text-muted-foreground text-sm">{t("Rejected")}</p>}
      {update && (
        <div className="flex flex-wrap items-end gap-3">
          {!item.rejected && (
            <div className="space-y-1">
              <label className="text-sm" htmlFor={`${id}-kind`}>
                {t("Category, item {number}", { number })}
              </label>
              <CategorySelect id={`${id}-kind`} value={item.kind} onChange={(kind) => update({ kind })} />
            </div>
          )}
          <Button
            type="button"
            variant="outline"
            aria-label={item.rejected ? t("Restore item {number}", { number }) : t("Reject item {number}", { number })}
            onClick={() => update({ rejected: !item.rejected })}
          >
            {item.rejected ? t("Restore") : t("Reject")}
          </Button>
        </div>
      )}
    </li>
  );
}

function AddRule({ lines, add }: { lines: string[]; add: (item: RuleItem) => void }) {
  const id = useId();
  const [lineInput, setLineInput] = useState("");
  const [kind, setKind] = useState<RuleItem["kind"]>("clarification");
  const line = Number(lineInput);
  const quote = Number.isSafeInteger(line) && line > 0 ? lines[line - 1] : undefined;
  const text = quote?.replace(/^\p{White_Space}+|\p{White_Space}+$/gu, "");

  return (
    <div className="space-y-2 rounded-md border p-3">
      <div className="flex flex-wrap items-end gap-3">
        <div className="space-y-1">
          <label className="text-sm" htmlFor={`${id}-line`}>
            {t("Source line")}
          </label>
          <Input
            id={`${id}-line`}
            className="w-24"
            type="number"
            min={1}
            max={lines.length}
            value={lineInput}
            onChange={(event) => setLineInput(event.currentTarget.value)}
            onKeyDown={(event) => {
              if (event.key === "Enter") event.preventDefault();
            }}
          />
        </div>
        <div className="space-y-1">
          <label className="text-sm" htmlFor={`${id}-kind`}>
            {t("New rule category")}
          </label>
          <CategorySelect id={`${id}-kind`} value={kind} onChange={setKind} />
        </div>
        <Button
          type="button"
          variant="outline"
          disabled={!text}
          onClick={() => {
            if (!text) return;
            add({ line, kind, text, rejected: false });
            setLineInput("");
          }}
        >
          {t("Add rule item")}
        </Button>
      </div>
      {text ? (
        <SourceQuote line={line} quote={quote} />
      ) : (
        <p className="text-muted-foreground text-sm">
          {t("To add an item, choose a non-empty source line (1–{count}).", { count: lines.length })}
        </p>
      )}
    </div>
  );
}

export function RuleSections({
  source,
  items,
  onChange,
}: {
  source: string;
  items: RuleItem[];
  onChange?: (items: RuleItem[]) => void;
}) {
  const lines = useMemo(() => source.split(/\r\n|\r|\n/), [source]);

  function section(kind: RuleItem["kind"], Heading: "h3" | "h4" = "h3") {
    const rows = items.map((item, index) => ({ item, index })).filter(({ item }) => item.kind === kind);
    return (
      <section className="space-y-2">
        <Heading className="font-medium">{titles[kind]}</Heading>
        {rows.length === 0 && <p className="text-muted-foreground text-sm">{t("No items identified.")}</p>}
        {rows.length > 0 && (
          <ul className="space-y-2">
            {rows.map(({ item, index }) => (
              <RuleRow
                key={`${item.line}:${index}`}
                item={item}
                number={index + 1}
                quote={lines[item.line - 1]}
                update={
                  onChange
                    ? (patch) => onChange(items.map((entry, i) => (i === index ? { ...entry, ...patch } : entry)))
                    : undefined
                }
              />
            ))}
          </ul>
        )}
      </section>
    );
  }

  return (
    <div className="min-w-0 space-y-4">
      <p className="text-muted-foreground text-sm">{t("Missing items do not imply permission.")}</p>
      {section("scope")}
      {section("exclusion")}
      <section className="space-y-2">
        <h3 className="font-medium">{t("Restrictions")}</h3>
        <div className="space-y-3 border-s ps-3">
          {section("prohibition", "h4")}
          {section("condition", "h4")}
        </div>
      </section>
      {section("clarification")}
      {onChange && <AddRule lines={lines} add={(item) => onChange([...items, item])} />}
    </div>
  );
}
