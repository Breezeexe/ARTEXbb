"use client";

import { useId, useLayoutEffect, useRef, useState } from "react";

import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { ApiError } from "@/lib/api-fetch";
import { policyApi, type RuleProposalWithSource, withRuleItems } from "@/lib/program-policy";

import { startRequest } from "../policy-state";
import { RuleIssues, RuleSections } from "./rule-sections";

function readFailure(status: number) {
  switch (status) {
    case 400:
      return t("Use a public HTTPS page without credentials or query parameters.");
    case 403:
      return t("Reading this page is not permitted.");
    case 409:
      return t("The rules have changed. Reopen the draft.");
    case 422:
      return t("No rules were found on this page.");
    case 424:
      return t("This page requires sign-in.");
    case 502:
      return t("The rules page is unavailable.");
    default:
      return t("The rules agent is unavailable or returned an invalid suggestion.");
  }
}

// The URL is local to this control. It has no form name and is never part of
// the draft. A new review replaces nothing until the whole request succeeds.
export function RulesPageRequest({
  companyId,
  hasContent,
  reading,
  onReading,
  onReview,
}: {
  companyId: number | null;
  hasContent: boolean;
  reading: boolean;
  onReading: (reading: boolean) => void;
  onReview: (value: RuleProposalWithSource) => void;
}) {
  const id = useId();
  const [url, setUrl] = useState("");
  const [replace, setReplace] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const cancel = useRef<(() => void) | null>(null);
  useLayoutEffect(() => () => cancel.current?.(), []);

  function finish() {
    cancel.current = null;
    onReading(false);
  }

  const canRequestReview = url.trim() !== "" && (!hasContent || replace);
  function requestPageReview() {
    if (!canRequestReview || reading || cancel.current) return;
    setError(null);
    setReplace(false);
    onReading(true);
    cancel.current = startRequest(
      (signal) => policyApi.reviewPage(companyId, url.trim(), signal),
      (answer) => {
        finish();
        onReview(answer);
      },
      (reason) => {
        finish();
        setError(readFailure(reason instanceof ApiError ? reason.status : 0));
      },
    );
  }

  return (
    <Field className="rounded-md border bg-muted/20 p-3">
      <FieldLabel htmlFor={id}>{t("Rules page URL")}</FieldLabel>
      <div className="flex flex-wrap gap-2">
        <Input
          id={id}
          className="min-w-40 flex-1"
          inputMode="url"
          autoComplete="off"
          spellCheck={false}
          placeholder="https://…"
          value={url}
          disabled={reading}
          aria-describedby={`${id}-hint`}
          onChange={(event) => {
            setUrl(event.currentTarget.value);
            setReplace(false);
            setError(null);
          }}
          onKeyDown={(event) => {
            if (event.key === "Enter") event.preventDefault();
          }}
        />
        {reading ? (
          <Button
            type="button"
            variant="outline"
            onClick={() => {
              cancel.current?.();
              finish();
            }}
          >
            {t("Cancel request")}
          </Button>
        ) : (
          <Button type="button" variant="secondary" disabled={!canRequestReview} onClick={requestPageReview}>
            {t("Ask agent to fill draft")}
          </Button>
        )}
      </div>
      <FieldDescription id={`${id}-hint`} role="status">
        {reading ? t("Reading rules…") : t("The agent reads only this public page on request. The link is not saved.")}
      </FieldDescription>
      {hasContent && url.trim() && !reading && (
        <label className="flex items-center gap-2 text-sm">
          <input type="checkbox" checked={replace} onChange={(event) => setReplace(event.currentTarget.checked)} />
          {t("Replace current draft fields")}
        </label>
      )}
      {error && (
        <FieldError>
          {error} {t("You can enter the rules manually.")}
        </FieldError>
      )}
    </Field>
  );
}

export function PageReviewEditor({
  value,
  label,
  onChange,
}: {
  value: RuleProposalWithSource;
  label: string;
  onChange: (value: RuleProposalWithSource | null) => void;
}) {
  const id = useId();
  const { source_document: source, rules_review: review } = value;
  const [edited, setEdited] = useState(false);
  return (
    <div className="space-y-4">
      <Field>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <FieldLabel htmlFor={id}>{label}</FieldLabel>
          <Button type="button" variant="outline" size="sm" onClick={() => onChange(null)}>
            {t("Reject suggestions")}
          </Button>
        </div>
        <Textarea id={id} name="source_document" dir="auto" readOnly rows={8} value={source} />
        <FieldDescription>
          {t("Extracted text may be incomplete. Compare the suggestions with the original page before saving.")}
        </FieldDescription>
      </Field>
      {edited && (
        <FieldDescription>
          {t("These warnings are from the last review. The edited rules will be checked when you save.")}
        </FieldDescription>
      )}
      <RuleIssues issues={value.ambiguities} />
      <RuleSections
        source={source}
        items={review.items}
        onChange={(items) => {
          setEdited(true);
          onChange(withRuleItems(value, items));
        }}
      />
    </div>
  );
}
