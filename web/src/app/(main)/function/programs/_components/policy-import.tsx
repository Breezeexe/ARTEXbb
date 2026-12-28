"use client";

import { useCallback, useId, useLayoutEffect, useRef, useState } from "react";

import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { t } from "@/i18n";
import { type PolicyDraftInput, policyApi } from "@/lib/program-policy";

import { policyFailure, startRequest } from "../policy-state";

type Preview =
  | { filename: string; state: "loading" }
  | { filename: string; state: "ready" | "submitted"; draft: PolicyDraftInput }
  | { filename: string; state: "error"; message: string };

function importFailure(error: unknown) {
  const status = error instanceof Error && "status" in error ? Number(error.status) : error;
  switch (status) {
    case 415:
      return t("Choose a PDF, Markdown or TXT file.");
    case 422:
      return t(
        "This file is unreadable, empty, or has no extractable text. Use a text-based PDF or UTF-8 Markdown or TXT.",
      );
    case 501:
      return t("The local PDF reader is unavailable.");
    default:
      return policyFailure(error).message;
  }
}

export function PolicyImport({
  companyId,
  busy,
  error,
  onClearError,
  onCreate,
  onCancel,
}: {
  companyId: number;
  busy: boolean;
  error: string | null;
  onClearError: () => void;
  onCreate: (input: PolicyDraftInput) => void;
  onCancel: () => void;
}) {
  const id = useId();
  const fileInput = useRef<HTMLInputElement>(null);
  const [preview, setPreview] = useState<Preview | null>(null);
  const cancelPreview = useRef<(() => void) | null>(null);
  const savable = useRef<PolicyDraftInput | null>(null);

  const discard = useCallback(() => {
    savable.current = null;
    cancelPreview.current?.();
    cancelPreview.current = null;
  }, []);

  useLayoutEffect(() => discard, [discard]);

  function previewFile(file: File | undefined) {
    if (busy) return;
    discard();
    onClearError();
    if (!file) return setPreview(null);

    const filename = file.name;
    setPreview({ filename, state: "loading" });
    cancelPreview.current = startRequest(
      (signal) => policyApi.preview(companyId, file, signal),
      (draft) => {
        savable.current = draft;
        setPreview({ filename, state: "ready", draft });
      },
      (e) => {
        if (fileInput.current) fileInput.current.value = "";
        setPreview({ filename, state: "error", message: importFailure(e) });
      },
    );
  }

  function save() {
    if (busy || preview?.state !== "ready" || savable.current !== preview.draft) return;
    discard();
    if (fileInput.current) fileInput.current.value = "";
    setPreview({ ...preview, state: "submitted" });
    onCreate(preview.draft);
  }

  const issue = preview?.state === "error" ? preview.message : null;
  return (
    <div aria-busy={busy} className="space-y-4 rounded-lg border p-4">
      <div className="space-y-1">
        <h2 className="font-semibold">{t("Import rules for program #{id}", { id: companyId })}</h2>
        <FieldDescription>
          {t(
            "Compare the extracted text with your original file. Saving adds a new draft and leaves the current policy unchanged.",
          )}
        </FieldDescription>
      </div>
      <Field>
        <FieldLabel htmlFor={`${id}-file`}>{t("Rules file")}</FieldLabel>
        <Input
          id={`${id}-file`}
          ref={fileInput}
          type="file"
          accept=".pdf,.md,.markdown,.txt"
          disabled={busy}
          aria-invalid={Boolean(issue) || undefined}
          aria-describedby={issue ? `${id}-formats ${id}-issue` : `${id}-formats`}
          onChange={(event) => previewFile(event.currentTarget.files?.[0])}
        />
        <FieldDescription id={`${id}-formats`}>
          {t("Text-based PDF, UTF-8 Markdown or TXT. Maximum file size: 2 MiB.")}
        </FieldDescription>
        {preview && (
          <p>
            {t("Selected file:")} <bdi>{preview.filename}</bdi>
          </p>
        )}
        {issue && <FieldError id={`${id}-issue`}>{issue}</FieldError>}
      </Field>
      {preview?.state === "loading" && <p role="status">{t("Extracting text…")}</p>}
      {preview && "draft" in preview && (
        <section className="space-y-2" aria-labelledby={`${id}-preview`}>
          <h3 id={`${id}-preview`} className="font-medium">
            {t("Extracted text")}
          </h3>
          <pre className="max-h-96 overflow-auto whitespace-pre-wrap rounded-md bg-muted p-3 font-mono text-sm [overflow-wrap:anywhere]">
            {preview.draft.source_document}
          </pre>
        </section>
      )}
      {error && <FieldError>{error}</FieldError>}
      <div className="flex flex-wrap gap-2">
        <Button type="button" disabled={busy || preview?.state !== "ready"} onClick={save}>
          {busy ? t("Saving…") : t("Save draft")}
        </Button>
        <Button
          type="button"
          variant="outline"
          disabled={busy}
          onClick={() => {
            discard();
            onCancel();
          }}
        >
          {t("Cancel")}
        </Button>
      </div>
    </div>
  );
}
