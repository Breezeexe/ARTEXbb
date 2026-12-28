"use client";

import { useLayoutEffect, useRef, useState } from "react";

import { useRouter } from "next/navigation";

import { t } from "@/i18n";
import { ApiError } from "@/lib/api-fetch";
import { policyApi } from "@/lib/program-policy";
import { programsHref } from "@/lib/program-route";
import { useActiveCompanyID } from "@/stores/company/company-store";

import { CreateProgramForm } from "../_components/create-program-form";
import { policyFailure, startRequest } from "../policy-state";

export default function NewProgramPage() {
  const router = useRouter();
  const previous = useActiveCompanyID();
  const cancel = useRef<(() => void) | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  useLayoutEffect(() => () => cancel.current?.(), []);

  return (
    <div className="mx-auto max-w-3xl text-sm">
      <CreateProgramForm
        busy={busy}
        error={error}
        onCancel={() => router.replace(programsHref(previous))}
        onCreate={(input) => {
          if (cancel.current) return;
          setBusy(true);
          setError(null);
          cancel.current = startRequest(
            (signal) => policyApi.createProgram(input, signal),
            (version) => {
              // Reopen from the directory and persisted revision, never the submitted text.
              router.replace(`${programsHref(version.company_id)}&policy=${version.policy_version_id}`);
            },
            (e) => {
              cancel.current = null;
              setBusy(false);
              setError(
                e instanceof ApiError && e.status === 409
                  ? t("Program already exists; try a different name")
                  : policyFailure(e).message,
              );
            },
          );
        }}
      />
    </div>
  );
}
