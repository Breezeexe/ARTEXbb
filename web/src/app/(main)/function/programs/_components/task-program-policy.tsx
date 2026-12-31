"use client";

import * as React from "react";

import { t } from "@/i18n";
import { api } from "@/lib/api";
import { type PolicyMetadata, policyApi } from "@/lib/program-policy";
import { currentApprovedRevision, type TaskProgramPolicy } from "@/lib/task-program-policy";
import type { Company, Task } from "@/lib/types";

export function ProgramPolicyPreview({ policy }: { policy: TaskProgramPolicy }) {
  const entries = (rows: TaskProgramPolicy["scope"]) =>
    rows.map((row) => (row.kind === "wildcard" ? `*.${row.value}` : row.value)).join(" · ");
  return (
    <section className="space-y-2 rounded-md border p-3 text-sm" aria-label={t("Program rules")}>
      <div>
        {t("Program")} #{policy.company_id} · {t("Revision")} {policy.revision} · #{policy.policy_version_id}
      </div>
      {!policy.current && <p role="alert">{t("Task authorization is no longer current.")}</p>}
      <div>
        <strong>{t("Scope")}: </strong>
        {entries(policy.scope)}
      </div>
      <div>
        <strong>{t("Exclusions")}: </strong>
        {entries(policy.exclusions) || "—"}
      </div>
      <p>{t(policy.enforcement)}</p>
      <details>
        <summary>{t("Rules text")}</summary>
        <pre className="max-h-64 overflow-auto whitespace-pre-wrap">{policy.source_document}</pre>
      </details>
    </section>
  );
}

export function ProgramTaskPicker({
  companies,
  companyId,
  policyVersionId,
  onChange,
  onReady,
}: {
  companies: Company[];
  companyId?: number;
  policyVersionId?: number;
  onChange: (companyId: number | undefined, policyVersionId: number | undefined) => void;
  onReady: (ready: boolean) => void;
}) {
  const [versions, setVersions] = React.useState<{ companyId: number; rows: PolicyMetadata[] } | null>(null);
  const [preview, setPreview] = React.useState<TaskProgramPolicy | null>(null);
  const [error, setError] = React.useState("");
  React.useEffect(() => {
    const controller = new AbortController();
    setVersions(null);
    setPreview(null);
    setError("");
    onReady(false);
    if (companyId)
      policyApi
        .list(companyId, controller.signal)
        .then((rows) => {
          if (!controller.signal.aborted) setVersions({ companyId, rows });
        })
        .catch(() => {
          if (!controller.signal.aborted) setError(t("Failed to load"));
        });
    return () => controller.abort();
  }, [companyId, onReady]);
  React.useEffect(() => {
    const controller = new AbortController();
    setPreview(null);
    setError("");
    onReady(false);
    if (companyId && policyVersionId)
      api
        .programPolicyScope(companyId, policyVersionId, controller.signal)
        .then((p) => {
          if (
            !controller.signal.aborted &&
            p.current &&
            p.company_id === companyId &&
            p.policy_version_id === policyVersionId
          ) {
            setPreview(p);
            onReady(true);
          }
        })
        .catch(() => {
          if (!controller.signal.aborted) setError(t("Task authorization is unavailable."));
        });
    return () => controller.abort();
  }, [companyId, policyVersionId, onReady]);
  const current = versions && versions.companyId === companyId ? currentApprovedRevision(versions.rows) : undefined;
  return (
    <div className="grid gap-2">
      <label htmlFor="task-program">{t("Program")}</label>
      <select
        id="task-program"
        className="rounded-md border bg-background p-2"
        value={companyId ?? ""}
        onChange={(e) => {
          onReady(false);
          onChange(Number(e.target.value) || undefined, undefined);
        }}
      >
        <option value="">{t("Select program")}</option>
        {companies.map((company) => (
          <option key={company.id} value={company.id}>
            {company.name}
          </option>
        ))}
      </select>
      <label htmlFor="task-policy">{t("Approved rules revision")}</label>
      <select
        id="task-policy"
        className="rounded-md border bg-background p-2"
        value={policyVersionId ?? ""}
        disabled={!current}
        onChange={(e) => {
          onReady(false);
          onChange(companyId, Number(e.target.value) || undefined);
        }}
      >
        <option value="">{t("Select revision")}</option>
        {versions &&
          versions.companyId === companyId &&
          versions.rows
            .filter((v) => v.policy_version_id === current)
            .map((v) => (
              <option key={v.policy_version_id} value={v.policy_version_id}>
                {t("Revision")} {v.revision} · #{v.policy_version_id}
              </option>
            ))}
      </select>
      {error && <p role="alert">{error}</p>}
      {preview && preview.company_id === companyId && preview.policy_version_id === policyVersionId && (
        <ProgramPolicyPreview policy={preview} />
      )}
      <p className="text-muted-foreground text-xs">
        {t("The task is saved prepared and paused. Research starts only after an explicit Resume.")}
      </p>
    </div>
  );
}

export function TaskProgramPolicyCard({ task }: { task: Task }) {
  const [policy, setPolicy] = React.useState<TaskProgramPolicy | null>(null);
  const [error, setError] = React.useState(false);
  React.useEffect(() => {
    const controller = new AbortController();
    setPolicy(null);
    setError(false);
    let sequence = 0;
    const refresh = () => {
      const request = ++sequence;
      return api
        .taskProgramPolicy(task.id, controller.signal)
        .then((p) => {
          if (!controller.signal.aborted && request === sequence) {
            setPolicy(p);
            setError(false);
          }
        })
        .catch(() => {
          if (!controller.signal.aborted && request === sequence) {
            setPolicy(null);
            setError(true);
          }
        });
    };
    if (task.policy_version_id) {
      void refresh();
    }
    const timer = task.policy_version_id ? setInterval(() => void refresh(), 5000) : undefined;
    return () => {
      controller.abort();
      clearInterval(timer);
    };
  }, [task.id, task.policy_version_id]);
  if (!task.policy_version_id) return null;
  return (
    <div className="px-4">
      {error ? (
        <p role="alert">{t("Task authorization is unavailable.")}</p>
      ) : (
        policy && <ProgramPolicyPreview policy={policy} />
      )}
    </div>
  );
}
