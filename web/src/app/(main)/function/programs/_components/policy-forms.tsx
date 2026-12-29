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
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import {
  isPolicyJSON,
  isPolicyText,
  type PolicyAction,
  type PolicyDetail,
  type PolicyDraftInput,
  type PolicyMetadata,
  policyApi,
  type RuleProposalWithSource,
  standardDecisionReasonCodes,
  standardDecisionReasonText,
  validRuleItems,
  withRuleItems,
} from "@/lib/program-policy";

import { policyFailure, startRequest } from "../policy-state";
import { RuleIssues, RuleSections } from "./rule-sections";
import { PageReviewEditor, RulesPageRequest } from "./rules-page";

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
  initial?: PolicyDetail;
  busy: boolean;
  onCreate: (input: PolicyDraftInput) => void;
  onCancel: () => void;
  error: string | null;
}) {
  const id = useId();
  const [issue, setIssue] = useState<DraftIssue | null>(null);
  const current = useCurrentSubmit(submit);
  const [source, setSource] = useState(initial?.source_document ?? "");
  const [reading, setReading] = useState(false);
  const [pageReview, setPageReview] = useState<RuleProposalWithSource | null>(null);
  const [manualFields, setManualFields] = useState<Partial<PolicyDraftInput>>({});
  const [proposal, setProposal] = useState<RuleProposalWithSource | null>(() =>
    initial?.proposal
      ? {
          ...initial.proposal,
          source_document: initial.source_document,
          rules_review: { ...initial.proposal.rules_review, base_policy_version_id: initial.policy_version_id },
        }
      : null,
  );
  const [parsing, setParsing] = useState(false);
  const cancelParse = useRef<(() => void) | null>(null);
  const stale = !pageReview && proposal !== null && proposal.source_document !== source;
  const [edited, setEdited] = useState(false);
  const paste = useRef<string | undefined>(undefined);
  useLayoutEffect(() => () => cancelParse.current?.(), []);

  function parse(form: HTMLFormElement | null) {
    if (!form || busy || cancelParse.current) return;
    const data = new FormData(form);
    const hasFields = ["normalized_policy", "ambiguities"].some((key) => {
      const value = String(data.get(key) ?? "").trim();
      return value !== "" && value !== "{}" && value !== "[]";
    });
    if (
      (proposal || hasFields) &&
      !window.confirm(t("Replace the current rule items and manual edits with a new proposal?"))
    )
      return;
    setIssue(null);
    setParsing(true);
    cancelParse.current = startRequest(
      (signal) => policyApi.parse(companyId, source, signal),
      (next) => {
        cancelParse.current = null;
        setParsing(false);
        setEdited(false);
        setProposal({ ...next, source_document: source });
      },
      (error) => {
        cancelParse.current = null;
        setParsing(false);
        setIssue({ field: "source_document", message: policyFailure(error).message });
      },
    );
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || reading || current.current !== submit || cancelParse.current || stale) return;

    const data = new FormData(event.currentTarget);
    if (pageReview) {
      data.set("source_document", pageReview.source_document);
      data.set("source_type", "agent");
    } else if (source.replace(/\r\n?/g, "\n") === data.get("source_document")) {
      // Preserve exact line endings when the textarea only normalized a full paste.
      data.set("source_document", source);
    }
    const selection = pageReview ?? proposal;
    if (selection) {
      if (!validRuleItems(selection)) {
        setIssue({ field: "source_document", message: t("Enter valid text for every rule item.") });
        return;
      }
      data.set("normalized_policy", JSON.stringify({ rules_review: selection.rules_review }));
      data.delete("ambiguities");
    }
    const result = validateDraft(data);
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
    const defaults: Partial<PolicyDraftInput> = { source_type: "manual", normalized_policy: "{}" };
    return {
      ...editorProps,
      id: `${id}-${field}`,
      name: field,
      defaultValue: manualFields[field] ?? initial?.[field] ?? defaults[field] ?? "",
      onChange: (event: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) => {
        const value = event.currentTarget.value;
        setManualFields((previous) => ({ ...previous, [field]: value }));
      },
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
      aria-busy={busy || reading}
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
      <fieldset disabled={busy || parsing} hidden={!!pageReview}>
        <RulesPageRequest
          companyId={companyId}
          hasContent={
            !!(
              initial !== undefined ||
              source ||
              proposal ||
              manualFields.source_type ||
              manualFields.source_url ||
              manualFields.normalized_policy ||
              manualFields.ambiguities
            )
          }
          reading={reading}
          onReading={setReading}
          onReview={(next) => {
            setIssue(null);
            setPageReview(next);
          }}
        />
      </fieldset>
      <fieldset disabled={busy || reading}>
        <FieldGroup>
          <Field>
            <FieldLabel htmlFor={`${id}-version_label`}>{t("Version label (optional)")}</FieldLabel>
            <Input {...fieldProps("version_label")} />
            {fieldError("version_label")}
          </Field>
          {pageReview ? (
            <>
              <PageReviewEditor value={pageReview} label={t("Source document")} onChange={setPageReview} />
              {fieldError("source_document")}
            </>
          ) : (
            <>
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
                <Textarea
                  {...fieldProps("source_document")}
                  defaultValue={source}
                  rows={7}
                  required
                  onPaste={(event) => {
                    const { selectionStart, selectionEnd, value } = event.currentTarget;
                    paste.current =
                      selectionStart === 0 && selectionEnd === value.length
                        ? event.clipboardData.getData("text/plain")
                        : undefined;
                  }}
                  onChange={(event) => {
                    cancelParse.current?.();
                    cancelParse.current = null;
                    setParsing(false);
                    setIssue(null);
                    const value = event.currentTarget.value;
                    const original = paste.current ?? proposal?.source_document;
                    paste.current = undefined;
                    setSource(original?.replace(/\r\n?/g, "\n") === value ? original : value);
                  }}
                />
                {fieldError("source_document")}
              </Field>
              <div className="space-y-2">
                <Button
                  type="button"
                  variant="outline"
                  disabled={parsing || !source.trim()}
                  onClick={(event) => parse(event.currentTarget.form)}
                >
                  {parsing ? t("Parsing…") : t("Parse rules")}
                </Button>
                <FieldDescription>{t("Only the document text is parsed. No links are opened.")}</FieldDescription>
              </div>
              {proposal ? (
                <fieldset disabled={parsing || stale} className="min-w-0 space-y-3">
                  {stale && (
                    <FieldError>{t("The source changed. Restore it or parse again before saving.")}</FieldError>
                  )}
                  {edited && (
                    <FieldDescription>
                      {t("These warnings are from the last review. The edited rules will be checked when you save.")}
                    </FieldDescription>
                  )}
                  <RuleIssues issues={proposal.ambiguities} />
                  <RuleSections
                    source={proposal.source_document}
                    items={proposal.rules_review.items}
                    onChange={(items) => {
                      setEdited(true);
                      setProposal(withRuleItems(proposal, items));
                    }}
                  />
                </fieldset>
              ) : (
                <details className="space-y-3">
                  <summary className="cursor-pointer text-muted-foreground">{t("Advanced policy fields")}</summary>
                  <fieldset disabled={parsing} className="space-y-3">
                    <Field>
                      <FieldLabel htmlFor={`${id}-normalized_policy`}>
                        {t("Normalized policy (JSON object)")}
                      </FieldLabel>
                      <Textarea {...fieldProps("normalized_policy")} className="font-mono" rows={6} required />
                      {fieldError("normalized_policy")}
                    </Field>
                    <Field>
                      <FieldLabel htmlFor={`${id}-ambiguities`}>
                        {t("Ambiguous clauses (optional JSON array)")}
                      </FieldLabel>
                      <Textarea {...fieldProps("ambiguities")} className="font-mono" rows={3} />
                      {fieldError("ambiguities")}
                    </Field>
                  </fieldset>
                </details>
              )}
            </>
          )}
        </FieldGroup>
      </fieldset>
      {error && <FieldError>{error}</FieldError>}
      <div className="flex flex-wrap gap-2">
        <Button type="submit" disabled={busy || parsing || reading || stale}>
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
  policy: PolicyMetadata & Pick<PolicyDetail, "proposal" | "review_required">;
  busy: boolean;
  onDecide: (action: PolicyAction, reason: string) => void;
  error: string | null;
  onDismiss: () => void;
};

export function DecisionDialog(props: DecisionDialogProps) {
  const { policy } = props;
  if (policy.status === "draft" && policy.review_required) {
    return <p className="text-muted-foreground">{t("Open the draft editor and parse the rules before approval.")}</p>;
  }
  if (policy.status === "draft" && policy.proposal?.ambiguities.length) {
    return <p className="text-muted-foreground">{t("Resolve the disputed items in a new draft before approval.")}</p>;
  }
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
  const [reason, setReason] = useState("");
  const [preset, setPreset] = useState("");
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
  const reasonCodes = standardDecisionReasonCodes[action];
  const selectedPreset = reasonCodes.find((code) => code === preset);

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
          setReason("");
          setPreset("");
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
              aria-describedby={`${id}-reason-hint${issue ? ` ${id}-reason-error` : ""}`}
              value={reason}
              onChange={(event) => {
                setReason(event.currentTarget.value);
                setIssue(null);
              }}
            />
            <FieldDescription id={`${id}-reason-hint`}>
              {t("Access history shows standard reasons only. Custom notes are hidden.")}
            </FieldDescription>
            <div className="flex flex-wrap items-center gap-2">
              <NativeSelect
                size="sm"
                aria-label={t("Standard reason (optional)")}
                value={preset}
                disabled={busy}
                onChange={(event) => setPreset(event.currentTarget.value)}
              >
                <NativeSelectOption value="">{t("Standard reason (optional)")}</NativeSelectOption>
                {reasonCodes.map((code) => (
                  <NativeSelectOption key={code} value={code}>
                    {t(standardDecisionReasonText[code])}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={busy || !selectedPreset}
                onClick={() => {
                  if (busy || !selectedPreset) return;
                  setReason(standardDecisionReasonText[selectedPreset]);
                  setPreset("");
                  setIssue(null);
                }}
              >
                {reason ? t("Replace note with standard reason") : t("Use standard reason")}
              </Button>
            </div>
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
