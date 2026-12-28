import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { intlLocale, t } from "@/i18n";
import type { PolicyDetail, PolicyMetadata, PolicyStatus } from "@/lib/program-policy";
import { selectProgram } from "@/lib/program-route";

import { normalizedChanges } from "../policy-state";
import { RuleIssues, RuleSections } from "./rule-sections";

export function Status({ status }: { status: PolicyStatus }) {
  const labels = { draft: t("Draft"), approved: t("Approved"), revoked: t("Revoked") };
  const variants = { draft: "secondary", approved: "default", revoked: "destructive" } as const;
  return <Badge variant={variants[status]}>{labels[status]}</Badge>;
}

function Timestamp({ value }: { value: string }) {
  return (
    <time dateTime={value} title={value}>
      {new Date(value).toLocaleString(intlLocale)}
    </time>
  );
}

export function VersionList({ versions }: { versions: PolicyMetadata[] }) {
  if (!versions.length) return <p className="p-6 text-center text-muted-foreground">{t("No policy versions yet.")}</p>;
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>{t("Revision")}</TableHead>
          <TableHead>{t("Status")}</TableHead>
          <TableHead>{t("Source type")}</TableHead>
          <TableHead>{t("Created by")}</TableHead>
          <TableHead>{t("Created at")}</TableHead>
          <TableHead>SHA-256</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {versions.map((v) => (
          <TableRow key={v.policy_version_id}>
            <TableCell>
              <Button
                variant="link"
                className="h-auto max-w-64 justify-start px-0"
                onClick={() => selectProgram(v.company_id, v.policy_version_id)}
              >
                #{v.revision} <bdi className="truncate">{v.version_label}</bdi>
              </Button>
            </TableCell>
            <TableCell>
              <Status status={v.status} />
            </TableCell>
            <TableCell className="max-w-40 truncate">
              <bdi>{v.source_type}</bdi>
            </TableCell>
            <TableCell>{v.created_by}</TableCell>
            <TableCell>
              <Timestamp value={v.created_at} />
            </TableCell>
            <TableCell className="font-mono" title={v.content_sha256}>
              {v.content_sha256.slice(0, 12)}…
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  );
}

function TextBlock({ label, value }: { label: string; value: string }) {
  return (
    <section className="min-w-0 space-y-2">
      <h3 className="font-medium">{label}</h3>
      <pre
        dir="ltr"
        className="whitespace-pre-wrap rounded-md bg-muted p-3 font-mono text-xs leading-relaxed [overflow-wrap:anywhere]"
      >
        {value}
      </pre>
    </section>
  );
}

export function PolicyDocument({ policy }: { policy: PolicyDetail }) {
  return (
    <Card>
      <CardHeader>
        <div className="flex flex-wrap items-center gap-2">
          <h2 className="font-semibold text-lg">
            {t("Revision")} #{policy.revision} <bdi>{policy.version_label}</bdi>
          </h2>
          <Status status={policy.status} />
        </div>
        <p className="text-muted-foreground">
          {t("Created by")} {policy.created_by} · <Timestamp value={policy.created_at} />
        </p>
        <p>
          {t("Source type")}: <bdi>{policy.source_type}</bdi> {policy.source_url && <bdi>· {policy.source_url}</bdi>}
        </p>
        <p className="font-mono text-muted-foreground text-xs">SHA-256: {policy.content_sha256}</p>
      </CardHeader>
      <CardContent className="grid gap-4 lg:grid-cols-2">
        <TextBlock label={t("Source document")} value={policy.source_document} />
        {policy.proposal ? (
          <div className="min-w-0 space-y-4">
            <RuleIssues issues={policy.proposal.ambiguities} />
            <RuleSections source={policy.source_document} items={policy.proposal.rules_review.items} />
          </div>
        ) : (
          <>
            <TextBlock label={t("Normalized policy")} value={policy.normalized_policy} />
            <TextBlock label={t("Ambiguous clauses")} value={policy.ambiguities} />
          </>
        )}
        <section>
          <h3 className="mb-2 font-medium">{t("Decision history")}</h3>
          {policy.decisions.length === 0 && <p className="text-muted-foreground">{t("No decisions yet.")}</p>}
          <ol className="space-y-3">
            {policy.decisions.map((d) => (
              <li key={d.status}>
                <Status status={d.status} /> · {t("Operator")} #{d.actor_id} · <Timestamp value={d.decided_at} />
                <p className="mt-1 whitespace-pre-wrap" dir="auto">
                  {d.reason}
                </p>
              </li>
            ))}
          </ol>
        </section>
      </CardContent>
    </Card>
  );
}

export function PolicyDiff({ before, after }: { before: string; after: string }) {
  const changes = normalizedChanges(before, after);
  if (!changes.length) return <p>{t("No changes to the normalized policy.")}</p>;
  return (
    <div dir="ltr" className="space-y-2 font-mono text-xs">
      {changes.map((change) => (
        <div key={change.key}>
          <strong>{JSON.stringify(change.key)}</strong>
          {change.before !== undefined && (
            <pre className="whitespace-pre-wrap bg-destructive/10 p-2">− {change.before}</pre>
          )}
          {change.after !== undefined && (
            <pre className="whitespace-pre-wrap bg-emerald-500/10 p-2">+ {change.after}</pre>
          )}
        </div>
      ))}
    </div>
  );
}
