"use client";

import { type FormEvent, useId, useLayoutEffect, useRef, useState } from "react";

import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import {
  isPolicyJSON,
  isPolicyText,
  type PolicyAction,
  type PolicyDraftInput,
  type PolicyMetadata,
} from "@/lib/program-policy";

const editorProps = { autoComplete: "off", autoCapitalize: "off", spellCheck: false } as const;

type DraftField = keyof PolicyDraftInput;
type DraftIssue = { field: DraftField; message: string };
type Submit = (event: FormEvent<HTMLFormElement>) => void;

// Only the currently committed render may submit. Consume it before the
// write starts; an editable error publishes a new handler, not a replay.
function useCurrentSubmit(submit: Submit) {
  const current = useRef<Submit | null>(null);
  useLayoutEffect(() => {
    current.current = submit;
    return () => {
      current.current = null;
    };
  }, [submit]);
  return current;
}

export function validateDraft(data: FormData): { input: PolicyDraftInput } | { issue: DraftIssue } {
  const values = {
    version_label: String(data.get("version_label") ?? ""),
    source_type: String(data.get("source_type") ?? ""),
    source_url: String(data.get("source_url") ?? ""),
    source_document: String(data.get("source_document") ?? ""),
    normalized_policy: String(data.get("normalized_policy") ?? ""),
    ambiguities: String(data.get("ambiguities") ?? ""),
  };
  if (!/\P{White_Space}/u.test(values.source_type)) {
    return { issue: { field: "source_type", message: t("Enter a source type.") } };
  }
  if (values.source_document === "") {
    return { issue: { field: "source_document", message: t("Enter the source document.") } };
  }
  for (const field of ["source_type", "source_document", "version_label", "source_url"] as const) {
    if (!isPolicyText(values[field])) {
      return { issue: { field, message: t("Remove invalid text characters.") } };
    }
  }
  if (!isPolicyJSON(values.normalized_policy, "{")) {
    return { issue: { field: "normalized_policy", message: t("Enter a valid JSON object.") } };
  }
  const hasAmbiguities = /\P{White_Space}/u.test(values.ambiguities);
  if (hasAmbiguities && !isPolicyJSON(values.ambiguities, "[")) {
    return { issue: { field: "ambiguities", message: t("Enter a valid JSON array or leave this field empty.") } };
  }
  return {
    input: {
      version_label: values.version_label,
      source_type: values.source_type,
      source_url: values.source_url,
      source_document: values.source_document,
      // Preserve numeric precision and the original JSON tokens for the API.
      normalized_policy: values.normalized_policy,
      ...(hasAmbiguities ? { ambiguities: values.ambiguities } : {}),
    },
  };
}

export function DraftForm({
  companyId,
  initial,
  busy,
  onCreate,
  onCancel,
  error,
}: {
  companyId: number;
  initial?: PolicyDraftInput;
  busy: boolean;
  onCreate: (input: PolicyDraftInput) => void;
  onCancel: () => void;
  error: string | null;
}) {
  const id = useId();
  const [issue, setIssue] = useState<DraftIssue | null>(null);
  const current = useCurrentSubmit(submit);

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || current.current !== submit) return;

    const result = validateDraft(new FormData(event.currentTarget));
    if ("issue" in result) {
      setIssue(result.issue);
      const control = event.currentTarget.elements.namedItem(result.issue.field);
      if (control instanceof HTMLElement) control.focus();
      return;
    }
    current.current = null;
    setIssue(null);
    onCreate(result.input);
  }

  function fieldProps(field: DraftField) {
    return {
      ...editorProps,
      id: `${id}-${field}`,
      name: field,
      defaultValue: initial?.[field] ?? (field === "source_type" ? "manual" : ""),
      "aria-invalid": issue?.field === field || undefined,
      "aria-describedby": issue?.field === field ? `${id}-${field}-error` : undefined,
    };
  }

  function fieldError(field: DraftField) {
    return issue?.field === field ? <FieldError id={`${id}-${field}-error`}>{issue.message}</FieldError> : null;
  }

  return (
    <form
      className="space-y-4 rounded-lg border p-4"
      aria-labelledby={`${id}-title`}
      aria-describedby={`${id}-description`}
      aria-busy={busy}
      method="post"
      autoComplete="off"
      noValidate
      onSubmit={submit}
    >
      <div className="space-y-1">
        <h2 id={`${id}-title`} className="font-semibold">
          {t("Create policy draft for program #{id}", { id: companyId })}
        </h2>
        <FieldDescription id={`${id}-description`}>
          {t("Saving adds a new draft only. Do not enter credentials or secrets.")}
        </FieldDescription>
      </div>
      <fieldset disabled={busy}>
        <FieldGroup>
          <Field>
            <FieldLabel htmlFor={`${id}-version_label`}>{t("Version label (optional)")}</FieldLabel>
            <Input {...fieldProps("version_label")} />
            {fieldError("version_label")}
          </Field>
          <Field>
            <FieldLabel htmlFor={`${id}-source_type`}>{t("Source type")}</FieldLabel>
            <Input {...fieldProps("source_type")} required />
            {fieldError("source_type")}
          </Field>
          <Field>
            <FieldLabel htmlFor={`${id}-source_url`}>{t("Source URL (optional)")}</FieldLabel>
            <Input {...fieldProps("source_url")} inputMode="url" />
            {fieldError("source_url")}
          </Field>
          <Field>
            <FieldLabel htmlFor={`${id}-source_document`}>{t("Source document")}</FieldLabel>
            <Textarea {...fieldProps("source_document")} rows={5} required />
            {fieldError("source_document")}
          </Field>
          <Field>
            <FieldLabel htmlFor={`${id}-normalized_policy`}>{t("Normalized policy (JSON object)")}</FieldLabel>
            <Textarea {...fieldProps("normalized_policy")} className="font-mono" rows={6} required />
            {fieldError("normalized_policy")}
          </Field>
          <Field>
            <FieldLabel htmlFor={`${id}-ambiguities`}>{t("Ambiguous clauses (optional JSON array)")}</FieldLabel>
            <Textarea {...fieldProps("ambiguities")} className="font-mono" rows={3} />
            {fieldError("ambiguities")}
          </Field>
        </FieldGroup>
      </fieldset>
      {error && <FieldError>{error}</FieldError>}
      <div className="flex flex-wrap gap-2">
        <Button type="submit" disabled={busy}>
          {busy ? t("Saving…") : t("Create draft")}
        </Button>
        <Button
          type="button"
          variant="outline"
          disabled={busy}
          onClick={() => {
            current.current = null;
            onCancel();
          }}
        >
          {t("Cancel")}
        </Button>
      </div>
    </form>
  );
}

export function policyActionFor(status: PolicyMetadata["status"]): PolicyAction | null {
  if (status === "draft") return "approve";
  if (status === "approved") return "revoke";
  return null;
}

export function decisionReasonError(reason: string): string | null {
  if (!/\P{White_Space}/u.test(reason)) return t("Enter a reason for this decision.");
  return isPolicyText(reason) ? null : t("Remove invalid text characters.");
}

type DecisionDialogProps = {
  policy: PolicyMetadata;
  busy: boolean;
  onDecide: (action: PolicyAction, reason: string) => void;
  error: string | null;
  onDismiss: () => void;
};

export function DecisionDialog(props: DecisionDialogProps) {
  const { policy } = props;
  // Remount the confirmation form if the selected record or available action changes.
  return <PolicyDecision key={`${policy.company_id}:${policy.policy_version_id}:${policy.status}`} {...props} />;
}

function PolicyDecision({ policy, busy, onDecide, error, onDismiss }: DecisionDialogProps) {
  const id = useId();
  const [confirmation, setConfirmation] = useState<symbol | null>(null);
  const current = useRef<symbol | null>(null);
  useLayoutEffect(
    () => () => {
      current.current = null;
    },
    [],
  );
  const [issue, setIssue] = useState<string | null>(null);
  const action = policyActionFor(policy.status);
  const currentSubmit = useCurrentSubmit(submit);

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !action || !confirmation || confirmation !== current.current || currentSubmit.current !== submit)
      return;
    const reason = String(new FormData(event.currentTarget).get("reason") ?? "");
    const reasonError = decisionReasonError(reason);
    setIssue(reasonError);
    if (reasonError) {
      const control = event.currentTarget.elements.namedItem("reason");
      if (control instanceof HTMLElement) control.focus();
      return;
    }
    currentSubmit.current = null;
    onDecide(action, reason);
  }

  if (!action) return null;
  const approve = action === "approve";
  const variant = approve ? "default" : "destructive";
  const confirmLabel = approve ? t("Confirm approval") : t("Confirm revocation");

  return (
    <Dialog
      open={confirmation !== null}
      onOpenChange={(next) => {
        if (busy) return;
        // A canceled form cannot submit into a later opening of this dialog.
        current.current = next ? Symbol() : null;
        setConfirmation(current.current);
        if (!next) {
          setIssue(null);
          onDismiss();
        }
      }}
    >
      <DialogTrigger asChild>
        <Button type="button" variant={variant} disabled={busy}>
          {approve ? t("Approve policy") : t("Revoke policy")}
        </Button>
      </DialogTrigger>
      <DialogContent showCloseButton={!busy} className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{approve ? t("Confirm policy approval") : t("Confirm policy revocation")}</DialogTitle>
          <DialogDescription>
            {t("Program #{id}, revision {revision} (policy #{policyId}).", {
              id: policy.company_id,
              revision: policy.revision,
              policyId: policy.policy_version_id,
            })}{" "}
            {approve
              ? t("Approval does not start a run. It cannot be undone; this version can only be revoked.")
              : t("Revocation is permanent. This version cannot be approved or used for new actions again.")}
          </DialogDescription>
        </DialogHeader>
        <form className="space-y-4" method="post" autoComplete="off" noValidate aria-busy={busy} onSubmit={submit}>
          <Field>
            <FieldLabel htmlFor={`${id}-reason`}>{t("Decision reason (required)")}</FieldLabel>
            <Textarea
              {...editorProps}
              id={`${id}-reason`}
              name="reason"
              required
              disabled={busy}
              aria-invalid={Boolean(issue) || undefined}
              aria-describedby={issue ? `${id}-reason-error` : undefined}
            />
            {issue && <FieldError id={`${id}-reason-error`}>{issue}</FieldError>}
          </Field>
          {error && <FieldError>{error}</FieldError>}
          <DialogFooter>
            <DialogClose asChild>
              <Button type="button" variant="outline" disabled={busy}>
                {t("Cancel")}
              </Button>
            </DialogClose>
            <Button type="submit" variant={variant} disabled={busy}>
              {busy ? t("Saving…") : confirmLabel}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
