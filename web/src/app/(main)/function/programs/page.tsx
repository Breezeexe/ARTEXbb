"use client";

import { useCallback, useId, useLayoutEffect, useRef, useState } from "react";

import Link from "next/link";

import { ArrowLeft, Plus, RefreshCw } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { useLocationSearch } from "@/hooks/use-query-state";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { type PolicyDetail, type PolicyDraftInput, type PolicyMetadata, policyApi } from "@/lib/program-policy";
import {
  currentProgramRoute,
  onProgramsRoute,
  ownsProgramRoute,
  programRoute,
  selectProgram,
} from "@/lib/program-route";
import { switchProgram, useCompanyStore } from "@/stores/company/company-store";

import { AccessHistory } from "./_components/access-history";
import { DecisionDialog, DraftForm, policyActionFor } from "./_components/policy-forms";
import { PolicyImport } from "./_components/policy-import";
import { PolicyDiff, PolicyDocument, Status, VersionList } from "./_components/policy-view";
import { ProgramDocuments } from "./_components/program-documents";
import { ProgramReports } from "./_components/program-reports";
import {
  extendsVersion,
  type PolicySnapshot,
  policyDecision,
  policyFailure,
  policySession,
  readPolicySnapshot,
  startRequest,
} from "./policy-state";

function Loading() {
  return (
    <p role="status" className="py-6 text-center text-muted-foreground">
      {t("Loading…")}
    </p>
  );
}

function RevocationNotice({ revision }: { revision: number }) {
  return (
    <p role="status" className="rounded-lg border border-dashed p-4">
      {t("Policy revision #{revision} was revoked. It no longer authorizes new or queued external actions.", {
        revision,
      })}
    </p>
  );
}

function Failure({ message, retry }: { message: string; retry: () => void }) {
  return (
    <div className="flex flex-wrap items-center gap-3 rounded-lg border p-4">
      <p role="alert">{message}</p>
      <Button variant="outline" onClick={retry}>
        {t("Reload")}
      </Button>
    </div>
  );
}

type DirectoryCheck = {
  owner: number | null;
  // A new route needs a new check; a refresh retains the original floor.
  minimum: number;
  request: number;
  switching: boolean;
};

// Only an unqualified entry can use the saved preference. In particular a
// malformed deep link (null) must never inherit an owner for its policy.
function directoryOwner(route: ReturnType<typeof programRoute>, state: ReturnType<typeof useCompanyStore.getState>) {
  if (!route) return null;
  return route.companyId ?? (state.restorePending ? state.savedCompanyId : null);
}

export default function ProgramsPage() {
  const [session] = useState(policySession);
  const route = programRoute(useLocationSearch());
  const pending = useCompanyStore((s) => s.restorePending);
  const owner = useCompanyStore((s) => directoryOwner(route, s));
  const restoring = pending && route?.companyId === null;
  const [check, setCheck] = useState<DirectoryCheck | null>(null);
  const [refresh, setRefresh] = useState(0);
  const [missingSelection, setMissingSelection] = useState<string | null>(null);
  const selection = `${owner}:${route?.policyId}`;
  const [removed, setRemoved] = useState(false);
  const [unsavedReport, setUnsavedReport] = useState(false);
  const directory = useCompanyStore((s) => s.directory);
  const failure = useCompanyStore((s) => s.directoryFailure);
  const companyId = useCompanyStore((s) => s.companyId);
  const companyName = useCompanyStore((s) => s.companyName);
  const setCompany = useCompanyStore((s) => s.setCompany);
  const rememberDocument = useCompanyStore((s) => s.rememberDocument);

  useLayoutEffect(() => {
    void refresh;
    if (!onProgramsRoute()) return;
    const request = useCompanyStore
      .getState()
      .loadDirectory(
        api.companies,
        () => onProgramsRoute() && directoryOwner(currentProgramRoute(), useCompanyStore.getState()) === owner,
      );
    setCheck((last) => {
      const sameOwner = last?.owner === owner;
      return {
        owner,
        minimum: sameOwner ? last.minimum : request.revision,
        request: request.revision,
        switching: sameOwner ? last.switching : last !== null && owner !== null,
      };
    });
    return request.cancel;
  }, [owner, refresh]);

  // A committed revision supersedes older errors, regardless of which view
  // fetched it. Only this page resolves the route to a positive selection.
  const current = check?.owner === owner ? check : null;
  const fresh = current && directory && directory.revision >= current.minimum ? directory.rows : null;
  const missing = owner !== null && fresh !== null && !fresh.some((c) => c.id === owner);
  // Canonicalizing a missing owner from a fallback is not a newer success.
  const removedOwner = removed && owner === null;
  const error =
    failure && (removedOwner || (current && failure.revision >= current.minimum))
      ? policyFailure(failure.status).message
      : null;
  // During an explicit owner change, a concurrent sidebar read can veto
  // the route, but the page must complete a check for the new selection.
  useLayoutEffect(() => {
    if (!current?.switching || !directory || missing) return;
    if (directory.revision === current.request) setCheck({ ...current, switching: false });
    else if (directory.revision > current.request) setRefresh((n) => n + 1);
  }, [current, directory, missing]);
  // An older fallback cannot confirm a new owner after a newer failure.
  const companies =
    (error && owner !== companyId) || (current?.switching && directory?.revision !== current.request) ? null : fresh;
  const company = owner === null ? undefined : companies?.find((c) => c.id === owner);
  useLayoutEffect(() => {
    // A Next navigation can publish the destination URL before unmount.
    if (!onProgramsRoute()) return;
    // Keep the last confirmed preference on disk until even an explicit
    // link has been checked. Neither ID is an active filter in the meantime.
    if (pending && !companies) return;
    if (restoring) {
      if (currentProgramRoute()?.companyId !== null) return;
      if (company) selectProgram(company.id, null, "replace");
    }
    if (missingSelection && missingSelection !== selection) setMissingSelection(null);
    const confirmed = missingSelection === selection ? undefined : company;
    const id = confirmed?.id ?? null;
    if (pending && missing) {
      // A broken link leads to the list, not to another program. A different
      // saved choice that still exists remains available on the next launch.
      useCompanyStore.getState().dismissRestore();
    } else if (pending || companyId !== id || companyName !== (confirmed?.name ?? "")) {
      setCompany(id, confirmed?.name);
    }
    if (owner !== null) setRemoved(!restoring && missing);
    if (missing && typeof window !== "undefined" && programRoute(window.location.search)?.companyId === owner) {
      selectProgram(null, null, "replace");
    }
  }, [
    companies,
    company,
    companyId,
    companyName,
    missing,
    owner,
    pending,
    restoring,
    setCompany,
    missingSelection,
    selection,
  ]);

  const retry = () => {
    setRemoved(false);
    setRefresh((n) => n + 1);
  };
  return (
    <div className="space-y-5 text-sm [overflow-wrap:anywhere]">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="font-semibold text-xl tracking-tight">{t("Programs")}</h1>
        <div className="flex flex-wrap gap-2">
          <Button asChild variant="outline">
            <Link prefetch={false} href="/function/assets?tab=company">
              {t("Manage programs")}
            </Link>
          </Button>
          <Button asChild>
            <Link prefetch={false} href="/function/programs/new">
              <Plus />
              {t("Add program")}
            </Link>
          </Button>
        </div>
      </div>
      {directory?.rows && (
        <NativeSelect
          className="w-full sm:max-w-sm"
          aria-label={t("Switch program")}
          value={missing || restoring ? "" : (owner ?? "")}
          onChange={(event) => {
            const id = Number(event.currentTarget.value);
            if (unsavedReport && !window.confirm(t("Discard unsaved changes?"))) return;
            switchProgram(id || null);
          }}
        >
          <NativeSelectOption value="">{t("Select a program")}</NativeSelectOption>
          {directory.rows.map((c) => (
            <NativeSelectOption key={c.id} value={c.id}>
              {c.name} · #{c.id}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      )}
      {removedOwner && !error && <Failure message={t("Program or policy version not found.")} retry={retry} />}
      {error && <Failure message={error} retry={retry} />}
      {!companies && !error && <Loading />}
      {companies && (
        <>
          {!route || (route.companyId && !company) ? (
            <Failure
              message={t("Program or policy version not found.")}
              retry={route ? retry : () => selectProgram(null)}
            />
          ) : null}
          {!companies.length && <p>{t("No programs found")}</p>}
          {company && route?.companyId === company.id && (
            <ProgramReports
              key={`reports:${company.id}:${route.reportId ?? "list"}`}
              companyId={company.id}
              reportId={route.reportId}
              onDirtyChange={setUnsavedReport}
            />
          )}
          {company && route?.companyId === company.id && route.policyId === null && route.reportId === undefined && (
            <ProgramDocuments
              companyId={company.id}
              documentId={route.documentId ?? null}
              onSelection={rememberDocument}
            />
          )}
          {company &&
            route?.companyId === company.id &&
            route.documentId === undefined &&
            route.reportId === undefined && (
              <ProgramPolicies
                key={selection}
                setMissingSelection={setMissingSelection}
                session={session}
                companyId={company.id}
                companyName={company.name}
                policyId={route.policyId}
                reloadDirectory={retry}
              />
            )}
        </>
      )}
    </div>
  );
}

type Selection = {
  session: ReturnType<typeof policySession>;
  setMissingSelection: (key: string | null) => void;
  companyId: number;
  companyName: string;
  policyId: number | null;
  reloadDirectory: () => void;
};

function ProgramPolicies({
  session,
  companyId,
  companyName,
  policyId,
  reloadDirectory,
  setMissingSelection,
}: Selection) {
  const [snapshot, setSnapshot] = useState<PolicySnapshot | null>(null);
  const policy = snapshot?.policy;
  const [draft, setDraft] = useState<"manual" | "import" | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [formError, setFormError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [refresh, setRefresh] = useState(0);
  const cancelWrite = useRef<(() => void) | null>(null);
  const [dialogEpoch, setDialogEpoch] = useState(0);
  // The floor outlives this panel; submit capability never does.
  const eligible = useRef<PolicySnapshot | null>(null);
  const rejectSnapshot = useCallback((message: string) => {
    eligible.current = null;
    setError(message);
    setBusy(false);
  }, []);

  function reload() {
    if (cancelWrite.current) return;
    eligible.current = null;
    if (policyId === null) setSnapshot(null);
    setBusy(true);
    reloadDirectory();
    setRefresh((n) => n + 1);
  }

  // The panel survives same-owner revalidation. Refresh the list and the
  // selected detail explicitly. Either failure invalidates the whole pair.
  useLayoutEffect(() => {
    void refresh;
    setBusy(true);
    setFormError(null);
    const stop = startRequest(
      (signal) => readPolicySnapshot(companyId, policyId, signal),
      (read) => {
        if (!ownsProgramRoute(companyId, policyId)) return;
        // Check the current floor at commit, not the one at GET start.
        const next = read && session.confirm(companyId, policyId, read);
        if (!next) return rejectSnapshot(policyFailure(409).message);
        setMissingSelection(null);
        eligible.current = next.unavailable ? null : next;
        setSnapshot(next);
        setError(null);
        setBusy(false);
      },
      (e) => {
        stop(); // Do not wait for, or accept a late 401 from, the sibling GET.
        if (!ownsProgramRoute(companyId, policyId)) return;
        if (e instanceof Error && "status" in e && e.status === 404) setMissingSelection(`${companyId}:${policyId}`);
        rejectSnapshot(policyFailure(e).message);
      },
    );
    return stop;
  }, [companyId, policyId, refresh, rejectSnapshot, session, setMissingSelection]);
  // The keyed panel owns the pending write. Leaving its exact route drops
  // both late successes (including navigation) and late validation errors.
  useLayoutEffect(
    () => () => {
      eligible.current = null;
      cancelWrite.current?.();
    },
    [],
  );

  function submit(request: (signal: AbortSignal) => Promise<PolicyMetadata>, fromRulesPage = false) {
    if (!snapshot || eligible.current !== snapshot || busy || cancelWrite.current) return;
    const floor = session.floor(companyId, policy?.policy_version_id ?? null);
    if (policy && (!floor || !extendsVersion(floor, policy))) return rejectSnapshot(policyFailure(409).message);
    if (!ownsProgramRoute(companyId, policyId)) return;
    eligible.current = null;
    setBusy(true);
    setFormError(null);
    cancelWrite.current = startRequest(
      request,
      (result) => {
        if (!ownsProgramRoute(companyId, policyId)) return;
        if (draft) {
          const exists = snapshot.versions.some(
            (v) => v.policy_version_id === result.policy_version_id || v.revision >= result.revision,
          );
          if (exists || !session.accept(result)) {
            cancelWrite.current = null;
            return rejectSnapshot(policyFailure(409).message);
          }
          selectProgram(companyId, result.policy_version_id);
        } else if (policy) {
          cancelWrite.current = null;
          if (!extendsVersion(policy, result) || !session.accept(result)) {
            rejectSnapshot(policyFailure(409).message);
            return;
          }
          // decide() checks the owner, version and exact transition. Retain
          // its metadata with the unchanged document, but only a subsequent
          // consistent read can unlock another decision.
          if (policyId !== null)
            setSnapshot({
              versions: snapshot.versions.map((row) =>
                row.policy_version_id === result.policy_version_id ? result : row,
              ),
              policy: { ...policy, ...result },
            });
          reload();
        }
      },
      (e) => {
        if (!ownsProgramRoute(companyId, policyId)) return;
        if (e instanceof Error && "status" in e && e.status === 404) setMissingSelection(`${companyId}:${policyId}`);
        const failure = policyFailure(e);
        if (draft === "manual" && e instanceof Error && "status" in e && e.status === 409) {
          // A new revision arrived. Keep the text and edits visible; the
          // server still requires a fresh proposal before it can be saved.
          eligible.current = snapshot;
          setFormError(
            fromRulesPage
              ? t("The rules have changed. Reopen the draft.")
              : t("A newer revision exists. Check your edits and parse the rules again before saving."),
          );
        } else if (failure.editable) {
          eligible.current = snapshot;
          setFormError(failure.message);
        } else rejectSnapshot(failure.message);
        cancelWrite.current = null;
        setBusy(false);
      },
    );
  }

  const confirmed = session.floor(companyId, policyId);
  if (error && busy) return <Loading />;
  if (error)
    return (
      <>
        {policyId && (
          <Button variant="ghost" onClick={() => selectProgram(companyId)}>
            <ArrowLeft />
            {t("Program policy")}
          </Button>
        )}
        <Failure message={error} retry={reload} />
        {confirmed && (
          <p>
            {t("Revision")} #{confirmed.revision} · <Status status={confirmed.status} />
          </p>
        )}
      </>
    );
  if (!snapshot)
    return (
      <>
        {policyId === null && confirmed?.status === "revoked" && <RevocationNotice revision={confirmed.revision} />}
        <Loading />
      </>
    );
  const { versions } = snapshot;
  const { latest, current } = policyDecision(versions, companyId);
  const pending = versions.find((v) => v.status === "draft");
  if (draft) {
    const props = {
      companyId,
      busy,
      error: formError,
      onCancel: () => {
        setFormError(null);
        setDraft(null);
      },
      onCreate: (input: PolicyDraftInput) =>
        submit((signal) => policyApi.create(companyId, input, signal), input.source_type === "agent"),
    };
    return draft === "manual" ? (
      <DraftForm {...props} initial={policy ?? undefined} />
    ) : (
      <PolicyImport {...props} onClearError={() => setFormError(null)} />
    );
  }

  return (
    <>
      <div className="flex flex-wrap items-center gap-2">
        {policyId !== null ? (
          <Button
            variant="ghost"
            disabled={busy}
            onClick={() => {
              eligible.current = null;
              selectProgram(companyId);
            }}
          >
            <ArrowLeft />
            {t("Program policy")}
          </Button>
        ) : (
          <h2 className="font-semibold text-base">{t("Current policy")}</h2>
        )}
        <Button
          className="ms-auto"
          variant="outline"
          size="icon"
          aria-label={t("Reload")}
          disabled={busy}
          onClick={reload}
        >
          <RefreshCw />
        </Button>
        {policyId === null && pending && (
          <Button variant="outline" disabled={busy} onClick={() => selectProgram(companyId, pending.policy_version_id)}>
            {t("Review draft #{revision}", { revision: pending.revision })}
          </Button>
        )}
        {policy?.status === "draft" && policy.proposal && versions.some((v) => v.revision > policy.revision) ? (
          <p className="text-muted-foreground">{t("A newer revision exists. This draft cannot be approved.")}</p>
        ) : (
          policy && (
            <DecisionDialog
              key={`${refresh}:${dialogEpoch}`}
              policy={policy}
              busy={busy}
              error={formError}
              onDismiss={() => setFormError(null)}
              onDecide={(action, reason) => {
                if (action !== policyActionFor(policy.status)) return;
                submit((signal) => policyApi.decide(companyId, policy.policy_version_id, action, reason, signal));
              }}
            />
          )
        )}
        {policy && policy.status !== "revoked" && (
          <Button disabled={busy} variant="outline" onClick={() => setDraft("manual")}>
            {t("Edit as new draft")}
          </Button>
        )}
        {!policy && !snapshot.unavailable && (
          <Button disabled={busy} onClick={() => setDraft("manual")}>
            <Plus />
            {t("Create draft")}
          </Button>
        )}
        {!snapshot.unavailable && (
          <Button disabled={busy} variant="outline" onClick={() => setDraft("import")}>
            {t("Import rules")}
          </Button>
        )}
      </div>
      {policyId !== null && current && (
        <p className="text-muted-foreground">
          {t("Current policy: revision #{revision}", { revision: current.revision })}
        </p>
      )}
      {snapshot.unavailable ? (
        <Failure message={policyFailure(503).message} retry={reload} />
      ) : (
        !current && <p className="rounded-lg border border-dashed p-4">{t("No policy is currently in effect.")}</p>
      )}
      {policyId === null && latest?.status === "revoked" && <RevocationNotice revision={latest.revision} />}
      <AccessHistory companyId={companyId} companyName={companyName} policyId={policyId} refresh={refresh} />
      {policy && (
        <>
          <PolicyDocument policy={policy} />
          {policyId !== null && !busy && versions.length > 1 && (
            <ComparePolicy
              policy={policy}
              versions={versions}
              onFailure={rejectSnapshot}
              onChange={() => {
                if (eligible.current !== snapshot) return;
                const next = { ...snapshot };
                eligible.current = next;
                setSnapshot(next);
                setDialogEpoch((n) => n + 1);
              }}
            />
          )}
        </>
      )}
      {policyId === null && versions.length > 0 && (
        <details className="rounded-lg border p-4">
          <summary className="cursor-pointer font-medium">{t("Version history")}</summary>
          <VersionList versions={versions} />
        </details>
      )}
    </>
  );
}

function ComparePolicy({
  policy,
  versions,
  onFailure,
  onChange,
}: {
  policy: PolicyDetail;
  versions: PolicyMetadata[];
  onFailure: (error: string) => void;
  onChange: () => void;
}) {
  const id = useId();
  const [otherId, setOtherId] = useState<number | null>(null);
  const [before, setBefore] = useState<string | null>(null);
  useLayoutEffect(() => {
    if (otherId)
      return startRequest(
        (signal) => policyApi.get(policy.company_id, otherId, signal),
        (other) => {
          const listed = versions.find((row) => row.policy_version_id === otherId);
          if (!listed || listed.status !== other.status || !extendsVersion(listed, other)) {
            onFailure(policyFailure(409).message);
            return;
          }
          setBefore(other.normalized_policy);
        },
        (e) => onFailure(policyFailure(e).message),
      );
  }, [policy.company_id, otherId, onFailure, versions]);
  return (
    <Card>
      <CardContent className="space-y-3">
        <div className="flex flex-wrap items-center gap-3">
          <label htmlFor={id}>{t("Compare normalized policy with")}</label>
          <NativeSelect
            id={id}
            value={otherId ?? ""}
            onChange={(event) => {
              onChange();
              setBefore(null);
              setOtherId(Number(event.currentTarget.value) || null);
            }}
          >
            <NativeSelectOption value="">{t("Select a revision")}</NativeSelectOption>
            {versions
              .filter((v) => v.policy_version_id !== policy.policy_version_id)
              .map((v) => (
                <NativeSelectOption key={v.policy_version_id} value={v.policy_version_id}>
                  {t("Revision")} #{v.revision}
                </NativeSelectOption>
              ))}
          </NativeSelect>
        </div>
        {otherId && !before && <Loading />}
        {before && <PolicyDiff before={before} after={policy.normalized_policy} />}
      </CardContent>
    </Card>
  );
}
