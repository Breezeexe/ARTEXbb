"use client";

import { useId, useState } from "react";

import { Button } from "@/components/ui/button";
import { t } from "@/i18n";

import { TextDiff } from "./text-diff";

export function ReportProposal({
  current,
  proposed,
  blocked,
  onDecide,
}: {
  current: string;
  proposed: string;
  blocked: boolean;
  onDecide: (decision: "accept" | "reject") => void;
}) {
  const [open, setOpen] = useState(false);
  const [complete, setComplete] = useState(false);
  const id = useId();
  return (
    <section className="min-w-0 space-y-3 rounded-lg border p-3">
      <Button
        variant="outline"
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        onClick={() => setOpen(!open)}
      >
        {t("Review proposed edit")}
      </Button>
      {open && (
        <div id={id} className="space-y-3">
          {current === proposed ? (
            <p role="status">{t("No differences.")}</p>
          ) : (
            <>
              <div className="max-h-96 overflow-auto">
                <TextDiff before={current} after={proposed} onCompleteChange={setComplete} />
              </div>
              <p className="text-muted-foreground text-sm">{t("Accepting this edit saves the report as Draft.")}</p>
            </>
          )}
          <div className="flex flex-wrap gap-2">
            <Button disabled={blocked || (current !== proposed && !complete)} onClick={() => onDecide("accept")}>
              {t("Accept edit")}
            </Button>
            <Button variant="outline" disabled={blocked} onClick={() => onDecide("reject")}>
              {t("Reject edit")}
            </Button>
          </div>
        </div>
      )}
    </section>
  );
}
