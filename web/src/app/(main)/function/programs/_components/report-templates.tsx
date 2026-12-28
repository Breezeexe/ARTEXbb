"use client";

import { useId } from "react";

import { Markdown } from "@/components/markdown";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { isReportTemplateKind, type ReportTemplateSelection, type ReportTemplateSettings } from "@/lib/program-reports";

import { useMarkdownTextarea } from "./use-markdown-textarea";

const marker = "{{report}}";

export function ReportTemplates({
  settings,
  selection,
  dirty,
  locked,
  writesBlocked,
  onChange,
  onSave,
  onCancel,
}: {
  settings: ReportTemplateSettings;
  selection: ReportTemplateSelection;
  dirty: boolean;
  locked: boolean;
  writesBlocked: boolean;
  onChange: (selection: ReportTemplateSelection) => void;
  onSave: () => void;
  onCancel: () => void;
}) {
  const fieldId = useId();
  const { selected, custom } = selection;
  const markdownField = useMarkdownTextarea(settings.custom, (text) => onChange({ selected, custom: text }), locked);
  const invalid = (selected === "custom" && !custom.trim()) || custom.indexOf(marker) !== custom.lastIndexOf(marker);
  const preview = selected === "custom" ? custom : settings[selected];
  return (
    <div className="space-y-3 border-t pt-3">
      <p className="text-muted-foreground text-sm">
        {t("The selected template applies only to new drafts created by the agent.")}
      </p>
      <label className="block font-medium" htmlFor={fieldId}>
        {t("Report template")}
      </label>
      <select
        id={fieldId}
        name="report-template"
        className="rounded-md border bg-background px-3 py-2"
        value={selected}
        disabled={locked}
        onChange={(event) => {
          const value = event.currentTarget.value;
          if (isReportTemplateKind(value)) onChange({ selected: value, custom });
        }}
      >
        <option value="universal">{t("Universal")}</option>
        <option value="platform">HackerOne</option>
        <option value="custom">{t("Custom")}</option>
      </select>
      <div className="grid gap-4 lg:grid-cols-2">
        {selected === "custom" && (
          <div className="min-w-0 space-y-2">
            <label className="block font-medium" htmlFor={`${fieldId}-custom`}>
              {t("Custom report template (Markdown)")}
            </label>
            <Textarea
              id={`${fieldId}-custom`}
              name="custom-template"
              className="min-h-40 font-mono"
              value={custom}
              spellCheck={false}
              {...markdownField}
              aria-describedby={`${fieldId}-help`}
            />
            <p id={`${fieldId}-help`} className="text-muted-foreground text-sm">
              {t("Use {marker} once to place the agent’s text. Without the marker, the text is appended.", { marker })}
            </p>
          </div>
        )}
        <section aria-labelledby={`${fieldId}-preview`} className="min-w-0 space-y-2">
          <h3 id={`${fieldId}-preview`} className="font-medium">
            {t("Preview")}
          </h3>
          <div className="max-h-[45vh] overflow-auto rounded-lg border bg-muted/20 p-3 [&_h1]:font-semibold [&_h1]:text-xl [&_h2]:font-semibold [&_h2]:text-lg [&_h3]:font-semibold">
            <Markdown text={preview} semanticHeadings allowLocalImages={false} />
          </div>
        </section>
      </div>
      <div className="flex flex-wrap gap-2">
        <Button disabled={writesBlocked || !dirty || invalid} onClick={onSave}>
          {t("Save template settings")}
        </Button>
        <Button variant="ghost" disabled={locked} onClick={onCancel}>
          {t("Cancel")}
        </Button>
      </div>
    </div>
  );
}
