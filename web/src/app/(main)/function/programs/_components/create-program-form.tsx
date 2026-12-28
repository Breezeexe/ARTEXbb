"use client";

import { type FormEvent, useId, useLayoutEffect, useRef, useState } from "react";

import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { type CreateProgramInput, isPolicyText, type RulesPageProposal } from "@/lib/program-policy";

import { PageReviewEditor, RulesPageRequest } from "./rules-page";

type ProgramField = "name" | "source_document";
type Issue = { field: ProgramField; message: string };

const maxNameLength = 255;

export function readProgramInput(
  nameValue: string,
  visibleRules: string,
  fullPaste?: string,
): { input: CreateProgramInput } | { issue: Issue } {
  const source_document = fullPaste?.replace(/\r\n?/g, "\n") === visibleRules ? fullPaste : visibleRules;
  const name = nameValue.replace(/^\p{White_Space}+|\p{White_Space}+$/gu, "");
  if (!name) return { issue: { field: "name", message: t("Enter a program name.") } };
  if (!isPolicyText(name)) return { issue: { field: "name", message: t("Remove invalid text characters.") } };
  if ([...name].length > maxNameLength) {
    return {
      issue: { field: "name", message: t("Program name must be at most {max} characters.", { max: maxNameLength }) },
    };
  }
  if (!/\P{White_Space}/u.test(source_document)) {
    return { issue: { field: "source_document", message: t("Enter the rules text.") } };
  }
  if (!isPolicyText(source_document)) {
    return { issue: { field: "source_document", message: t("Remove invalid text characters.") } };
  }
  return { input: { name, source_document } };
}

export function CreateProgramForm({
  busy,
  error,
  onCreate,
  onCancel,
}: {
  busy: boolean;
  error: string | null;
  onCreate: (input: CreateProgramInput) => void;
  onCancel: () => void;
}) {
  const id = useId();
  const [issue, setIssue] = useState<Issue | null>(null);
  const [reading, setReading] = useState(false);
  const [manual, setManual] = useState("");
  const [review, setReview] = useState<RulesPageProposal | null>(null);
  const pending = useRef(false);
  const fullPaste = useRef<string | undefined>(undefined);

  useLayoutEffect(() => {
    pending.current = busy;
  });

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || reading || pending.current) return;

    const nameField = event.currentTarget.elements.namedItem("name");
    const rulesField = event.currentTarget.elements.namedItem("source_document");
    if (!(nameField instanceof HTMLInputElement) || !(rulesField instanceof HTMLTextAreaElement)) return;
    // FormData would silently replace a lone UTF-16 surrogate before validation.
    const result = readProgramInput(
      nameField.value,
      review?.source_document ?? rulesField.value,
      review ? undefined : fullPaste.current,
    );
    if ("issue" in result) {
      setIssue(result.issue);
      (result.issue.field === "name" ? nameField : rulesField).focus();
      return;
    }
    if (review) {
      if (review.rules_review.items.some((item) => !item.text.trim() || !isPolicyText(item.text))) {
        setIssue({ field: "source_document", message: t("Enter valid text for every rule item.") });
        return;
      }
      result.input.review = review.rules_review;
    }
    pending.current = true;
    setIssue(null);
    onCreate(result.input);
  }

  function fieldProps(field: ProgramField) {
    return {
      id: `${id}-${field}`,
      name: field,
      required: true,
      "aria-invalid": issue?.field === field || undefined,
      "aria-describedby": issue?.field === field ? `${id}-${field}-error` : undefined,
    };
  }

  function fieldError(field: ProgramField) {
    return issue?.field === field ? <FieldError id={`${id}-${field}-error`}>{issue.message}</FieldError> : null;
  }

  return (
    <form
      className="space-y-4 rounded-lg border p-4"
      aria-labelledby={`${id}-title`}
      aria-describedby={`${id}-description`}
      aria-busy={busy || reading}
      method="post"
      autoComplete="off"
      noValidate
      onSubmit={submit}
    >
      <div className="space-y-1">
        <h2 id={`${id}-title`} className="font-semibold">
          {t("Create program")}
        </h2>
        <FieldDescription id={`${id}-description`}>
          {t("Saving adds a new draft only. Do not enter credentials or secrets.")}
        </FieldDescription>
      </div>
      <fieldset disabled={busy} hidden={!!review}>
        <RulesPageRequest
          companyId={null}
          hasContent={manual !== ""}
          reading={reading}
          onReading={setReading}
          onReview={(next) => {
            setIssue(null);
            setReview(next);
          }}
        />
      </fieldset>
      <fieldset disabled={busy || reading}>
        <FieldGroup>
          <Field>
            <FieldLabel htmlFor={`${id}-name`}>{t("Program name")}</FieldLabel>
            <Input {...fieldProps("name")} />
            {fieldError("name")}
          </Field>
          {review ? (
            <PageReviewEditor value={review} label={t("Rules text")} onChange={setReview} />
          ) : (
            <Field>
              <FieldLabel htmlFor={`${id}-source_document`}>{t("Rules text")}</FieldLabel>
              <Textarea
                {...fieldProps("source_document")}
                rows={8}
                defaultValue={manual}
                spellCheck={false}
                autoCapitalize="off"
                onPaste={(event) => {
                  const { selectionStart, selectionEnd, value } = event.currentTarget;
                  // Let the browser handle visible text, cursor and undo normally. A full
                  // paste can retain line endings that textarea itself normalizes to LF.
                  fullPaste.current =
                    selectionStart === 0 && selectionEnd === value.length
                      ? event.clipboardData.getData("text/plain")
                      : undefined;
                }}
                onInput={(event) => {
                  setManual(event.currentTarget.value);
                  if (event.nativeEvent.inputType !== "insertFromPaste") fullPaste.current = undefined;
                }}
              />
            </Field>
          )}
          {fieldError("source_document")}
        </FieldGroup>
      </fieldset>
      {!issue && error && <FieldError>{error}</FieldError>}
      <div className="flex flex-wrap gap-2">
        <Button type="submit" disabled={busy || reading}>
          {busy ? t("Saving…") : t("Create program")}
        </Button>
        <Button type="button" variant="outline" disabled={busy} onClick={onCancel}>
          {t("Cancel")}
        </Button>
      </div>
    </form>
  );
}
