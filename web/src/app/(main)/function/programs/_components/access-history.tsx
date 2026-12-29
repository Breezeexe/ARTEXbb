"use client";

import { useLayoutEffect, useState } from "react";

import { Button } from "@/components/ui/button";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { intlLocale, t } from "@/i18n";
import { ApiError } from "@/lib/api-fetch";
import {
  type AccessHistoryEvent,
  type AccessHistoryPage,
  policyApi,
  standardDecisionReasonText,
} from "@/lib/program-policy";
import { ownsProgramRoute } from "@/lib/program-route";

import { startRequest } from "../policy-state";

const sources = {
  operator: t("Operator"),
  rule: t("Rule"),
  model: t("Model"),
  system: t("System"),
  target_gate: t("Target gate"),
  turbo: t("Turbo (retired)"),
  unknown: t("Unknown"),
} satisfies Record<AccessHistoryEvent["source"], string>;

const actions = {
  policy: t("Policy"),
  target: t("Target access"),
  tool: t("Tool access"),
} satisfies Record<AccessHistoryEvent["action"], string>;

const outcomes = {
  allowed: t("Allowed"),
  denied: t("Denied"),
  revoked: t("Revoked"),
  timeout: t("Timed out"),
} satisfies Record<AccessHistoryEvent["outcome"], string>;

const reasons = {
  ...standardDecisionReasonText,
  policy_approved: t("Custom note hidden"),
  policy_revoked: t("Custom note hidden"),
  operator_approved: t("Approved by the operator"),
  operator_rejected: t("Rejected by the operator"),
  operator_revoked: t("Revoked by the operator"),
  rule_match: t("Matched a configured rule"),
  model_review: t("Model review"),
  pin_match: t("Matched the approved target"),
  exempt: t("Matched a target exemption"),
  rule_blocked: t("Blocked by an asset rule"),
  resolve_failed: t("Target resolution failed"),
  too_many: t("Too many targets needed approval"),
  gate_unavailable: t("Target gate was unavailable"),
  gate_disabled: t("Target gate was switched off"),
  operator_stop: t("The operator stopped the task"),
  task_deleted: t("The task was deleted"),
  cancelled: t("Work was cancelled"),
  timeout: t("Approval timed out"),
  policy_inactive: t("The policy revision was no longer in effect"),
  live_check_required: t("A live policy check was required"),
  scope_conflict: t("Additional company grants conflicted with the task binding"),
  retired: t("Retired authority"),
  unavailable: t("Reason not available"),
} satisfies Record<AccessHistoryEvent["reason"], string>;

function AccessHistoryTable({ events }: { events: AccessHistoryEvent[] }) {
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>{t("Date and time")}</TableHead>
          <TableHead>{t("Rules")}</TableHead>
          <TableHead>{t("Action")}</TableHead>
          <TableHead>{t("Decision")}</TableHead>
          <TableHead>{t("Source")}</TableHead>
          <TableHead>{t("Reason")}</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {events.map((event) => (
          <TableRow key={event.id}>
            <TableCell>
              <time dateTime={event.decided_at} title={event.decided_at}>
                {new Date(event.decided_at).toLocaleString(intlLocale)}
              </time>
            </TableCell>
            <TableCell>{t("Revision #{revision}", { revision: event.revision })}</TableCell>
            <TableCell>
              <div>{actions[event.action]}</div>
              {event.target_ref && (
                <div className="font-mono text-xs">{t("Target {ref}", { ref: event.target_ref })}</div>
              )}
              {event.task_id && <div className="text-muted-foreground">{t("Task #{id}", { id: event.task_id })}</div>}
              {event.request_id && (
                <div className="text-muted-foreground">{t("Request #{id}", { id: event.request_id })}</div>
              )}
            </TableCell>
            <TableCell>{outcomes[event.outcome]}</TableCell>
            <TableCell>{sources[event.source]}</TableCell>
            <TableCell>{reasons[event.reason]}</TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  );
}

type Selection = { companyId: number; companyName: string; policyId: number | null };

function AccessHistoryEntries({ companyId, companyName, policyId }: Selection) {
  const [page, setPage] = useState<AccessHistoryPage | null>(null);
  const [pending, setPending] = useState<{ before?: number } | null>({});
  const [failed, setFailed] = useState(false);

  useLayoutEffect(() => {
    const ownsRoute = () => ownsProgramRoute(companyId, policyId);
    if (!pending || !ownsRoute()) return;
    return startRequest(
      (signal) => policyApi.accessHistory(companyId, pending.before, signal),
      (next) => {
        if (!ownsRoute()) return;
        setPage((previous) => {
          if (!previous || pending.before === undefined) return next;
          const seen = new Set(previous.events.map(({ id }) => id));
          return { ...next, events: [...previous.events, ...next.events.filter(({ id }) => !seen.has(id))] };
        });
        setPending(null);
      },
      (error) => {
        if (!ownsRoute()) return;
        if (error instanceof ApiError && (error.status === 401 || error.status === 403 || error.status === 404)) {
          setPage(null);
          setPending(null);
        }
        setFailed(true);
      },
    );
  }, [companyId, policyId, pending]);

  return (
    <div className="mt-3 space-y-3">
      <p className="font-medium" dir="auto">
        {companyName}
      </p>
      <p className="text-muted-foreground text-sm">{t("Historical decisions do not grant current access.")}</p>
      {page &&
        (page.events.length ? (
          <AccessHistoryTable events={page.events} />
        ) : (
          <p>{t("No access decisions recorded.")}</p>
        ))}
      {failed && (
        <div className="space-y-2">
          <p role="alert">{t("Access history could not be loaded.")}</p>
          <Button
            type="button"
            variant="outline"
            onClick={() => {
              setFailed(false);
              setPending({ ...pending });
            }}
          >
            {t("Retry")}
          </Button>
        </div>
      )}
      {!failed && pending && <p role="status">{t("Loading access history…")}</p>}
      {!failed && !pending && page?.next_before !== undefined && (
        <Button type="button" variant="outline" onClick={() => setPending({ before: page.next_before })}>
          {t("Load older decisions")}
        </Button>
      )}
    </div>
  );
}

export function AccessHistory({ refresh, ...selection }: Selection & { refresh: number }) {
  const [expanded, setExpanded] = useState(false);
  return (
    <details className="rounded-lg border p-4" onToggle={(event) => setExpanded(event.currentTarget.open)}>
      <summary className="cursor-pointer font-medium">{t("Access history")}</summary>
      {expanded && <AccessHistoryEntries key={refresh} {...selection} />}
    </details>
  );
}
