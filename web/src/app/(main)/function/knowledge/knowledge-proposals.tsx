import { useLayoutEffect, useRef, useState } from "react";

import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { ApiError } from "@/lib/api-fetch";
import type { KnowledgeInput, KnowledgeNote } from "@/lib/knowledge";
import {
  type KnowledgeProposal,
  type KnowledgeProposalSummary,
  knowledgeProposalsApi,
} from "@/lib/knowledge-proposals";

type Review =
  | { summary: KnowledgeProposalSummary; state: "loading" | "failed" | "gone" }
  | { summary: KnowledgeProposalSummary; state: "ready" | "conflict"; proposal: KnowledgeProposal };

function isStatus(reason: unknown, status: number) {
  return reason instanceof ApiError && reason.status === status;
}

export function KnowledgeProposals({
  onClose,
  onAccept,
}: {
  onClose: () => void;
  onAccept: (note: KnowledgeNote) => void;
}) {
  const [list, setList] = useState<KnowledgeProposalSummary[] | "loading" | "failed">("loading");
  const [reload, setReload] = useState(0);
  const [review, setReview] = useState<Review | null>(null);
  const [busy, setBusy] = useState(false);
  const [failedDecision, setFailedDecision] = useState(false);
  const active = useRef<AbortController | null>(null);

  useLayoutEffect(() => {
    void reload;
    const controller = new AbortController();
    void knowledgeProposalsApi.list(controller.signal).then(
      (items) => {
        if (!controller.signal.aborted) setList(items);
      },
      () => {
        if (!controller.signal.aborted) setList("failed");
      },
    );
    return () => controller.abort();
  }, [reload]);

  useLayoutEffect(() => () => active.current?.abort(), []);

  function refreshList() {
    active.current?.abort();
    active.current = null;
    setReview(null);
    setFailedDecision(false);
    setList("loading");
    setReload((n) => n + 1);
  }

  function open(summary: KnowledgeProposalSummary) {
    if (busy) return;
    active.current?.abort();
    const controller = new AbortController();
    active.current = controller;
    setFailedDecision(false);
    setReview({ state: "loading", summary });
    void knowledgeProposalsApi.get(summary, controller.signal).then(
      (proposal) => {
        if (controller.signal.aborted) return;
        active.current = null;
        setReview({ state: "ready", summary, proposal });
      },
      (reason) => {
        if (controller.signal.aborted) return;
        active.current = null;
        setReview({ state: isStatus(reason, 404) ? "gone" : "failed", summary });
      },
    );
  }

  async function decide(action: "accept" | "reject") {
    if (active.current || !review || !("proposal" in review) || (action === "accept" && review.state !== "ready")) {
      return;
    }
    const { summary, proposal } = review;
    const controller = new AbortController();
    active.current = controller;
    setBusy(true);
    setFailedDecision(false);
    try {
      if (action === "accept") {
        const note = await knowledgeProposalsApi.accept(proposal, controller.signal);
        if (!controller.signal.aborted) onAccept(note);
      } else {
        await knowledgeProposalsApi.reject(proposal.id, controller.signal);
        if (controller.signal.aborted) return;
        setList((items) => (Array.isArray(items) ? items.filter((item) => item.id !== proposal.id) : items));
        setReview(null);
      }
    } catch (reason) {
      if (controller.signal.aborted) return;
      if (isStatus(reason, 404)) setReview({ state: "gone", summary });
      else if (isStatus(reason, 409)) setReview({ ...review, state: "conflict" });
      else setFailedDecision(true);
    } finally {
      if (!controller.signal.aborted) {
        active.current = null;
        setBusy(false);
      }
    }
  }

  return (
    <section aria-label={t("AI proposals")} className="min-w-0 space-y-4 rounded-lg border p-4">
      <header className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="font-semibold text-base">{t("AI proposals")}</h2>
        <div className="flex flex-wrap gap-2">
          <Button type="button" variant="outline" disabled={busy || list === "loading"} onClick={refreshList}>
            {t("Reload proposals")}
          </Button>
          <Button type="button" variant="ghost" disabled={busy} onClick={onClose}>
            {t("Close")}
          </Button>
        </div>
      </header>

      {list === "loading" && <p role="status">{t("Loading proposals…")}</p>}
      {list === "failed" && <p role="alert">{t("Proposals could not be loaded.")}</p>}
      {Array.isArray(list) &&
        (list.length ? (
          <ul className="divide-y rounded-lg border">
            {list.map((summary) => (
              <li key={summary.id} className="p-2">
                <Button
                  type="button"
                  variant={summary.id === review?.summary.id ? "secondary" : "ghost"}
                  aria-pressed={summary.id === review?.summary.id}
                  disabled={busy}
                  className="h-auto w-full justify-start whitespace-normal py-1.5 text-start [overflow-wrap:anywhere]"
                  onClick={() => open(summary)}
                >
                  {summary.title}
                </Button>
                <p className="px-2 text-muted-foreground text-xs">
                  {summary.note_id === null ? t("New note") : t("Edit note")}
                </p>
              </li>
            ))}
          </ul>
        ) : (
          <p role="status">{t("No pending proposals.")}</p>
        ))}

      {review?.state === "loading" && <p role="status">{t("Loading comparison…")}</p>}
      {review?.state === "gone" && <p role="alert">{t("This proposal is no longer available.")}</p>}
      {review?.state === "failed" && <p role="alert">{t("Comparison could not be loaded.")}</p>}
      {review && (review.state === "failed" || review.state === "conflict") && (
        <Button type="button" variant="outline" disabled={busy} onClick={() => open(review.summary)}>
          {t("Reload comparison")}
        </Button>
      )}
      {review && "proposal" in review && (
        <div className="space-y-3">
          {review.state === "conflict" ? (
            <p role="alert">{t("This note changed. Reload the comparison before accepting.")}</p>
          ) : (
            review.proposal.stale && (
              <p role="status">
                {t("This note changed after the proposal was made. Compare the latest note before accepting.")}
              </p>
            )
          )}
          <div className="flex flex-wrap gap-3">
            {review.proposal.current && <ProposalSnapshot title={t("Current note")} note={review.proposal.current} />}
            <ProposalSnapshot title={t("Proposed note")} note={review.proposal.proposed} />
          </div>
          <div className="flex flex-wrap gap-2">
            <Button type="button" disabled={busy || review.state !== "ready"} onClick={() => void decide("accept")}>
              {t("Accept proposal")}
            </Button>
            <Button type="button" variant="outline" disabled={busy} onClick={() => void decide("reject")}>
              {t("Reject proposal")}
            </Button>
          </div>
          {failedDecision && <p role="alert">{t("Proposal decision failed.")}</p>}
        </div>
      )}
    </section>
  );
}

// Show the exact text to be stored, without activating Markdown, HTML, or links.
function ProposalSnapshot({ title, note }: { title: string; note: KnowledgeInput }) {
  return (
    <section aria-label={title} className="min-w-[min(100%,16rem)] flex-1 space-y-2 rounded-lg border p-3">
      <h3 className="font-semibold">{title}</h3>
      <dl className="space-y-2">
        <div>
          <dt className="text-muted-foreground">{t("Title")}</dt>
          <dd className="whitespace-pre-wrap">{note.title}</dd>
        </div>
        <div>
          <dt className="text-muted-foreground">{t("Tags")}</dt>
          <dd>{note.tags.join(", ")}</dd>
        </div>
        <div>
          <dt className="text-muted-foreground">{t("Content")}</dt>
          <dd className="whitespace-pre-wrap font-mono">{note.content}</dd>
        </div>
        <div>
          <dt className="text-muted-foreground">{t("Links")}</dt>
          <dd>
            <ul className="space-y-2">
              {note.links.map(({ url, description }, index) => (
                // biome-ignore lint/suspicious/noArrayIndexKey: Links are a read-only list and may be identical.
                <li key={index} className="whitespace-pre-wrap">
                  {description}
                  <div className="font-mono">{url}</div>
                </li>
              ))}
            </ul>
          </dd>
        </div>
      </dl>
    </section>
  );
}
