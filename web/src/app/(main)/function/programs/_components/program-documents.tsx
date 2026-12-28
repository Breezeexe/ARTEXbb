"use client";

import { type FormEvent, useId, useLayoutEffect, useRef, useState } from "react";

import { ArrowLeft, Download, History, Plus } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Field, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { ApiError } from "@/lib/api-fetch";
import { NAVIGATION_EVENT } from "@/lib/navigation";
import { type DocumentSummary, documentApi, documentError, type ProgramDocument } from "@/lib/program-documents";
import { ownsDocumentRoute, selectDocument } from "@/lib/program-route";

import { startRequest } from "../policy-state";
import { DocumentHistory } from "./document-history";

type DocumentSelection = {
  companyId: number;
  documentId: number | "new" | null;
  onSelection?: (companyId: number, documentId: number | null) => void;
};

type LoadedDocuments = { rows: DocumentSummary[] } | { record: ProgramDocument } | { error: string };

export function ProgramDocuments(props: DocumentSelection) {
  const { companyId, documentId } = props;
  const [visit, setVisit] = useState(() => ({ key: 0, controller: new AbortController() }));
  // React can batch A → B → A into one render. Invalidate the editor
  // when the URL leaves this selection, even if the final key matches.
  useLayoutEffect(() => {
    function onNavigate() {
      if (ownsDocumentRoute(companyId, documentId) || visit.controller.signal.aborted) return;
      // In particular, a 401 can reach the session handler before React
      // unmounts the old panel. Cancel its transport in the event itself.
      visit.controller.abort();
      setVisit({ key: visit.key + 1, controller: new AbortController() });
    }
    window.addEventListener(NAVIGATION_EVENT, onNavigate);
    window.addEventListener("popstate", onNavigate);
    return () => {
      window.removeEventListener(NAVIGATION_EVENT, onNavigate);
      window.removeEventListener("popstate", onNavigate);
    };
  }, [companyId, documentId, visit]);
  return (
    <DocumentPanel
      key={`${companyId}:${documentId ?? "list"}:${visit.key}`}
      visit={visit.controller.signal}
      {...props}
    />
  );
}

function DocumentPanel({ companyId, documentId, onSelection, visit }: DocumentSelection & { visit: AbortSignal }) {
  const titleId = useId();
  const [loaded, setLoaded] = useState<LoadedDocuments | null>(null);
  const [attempt, setAttempt] = useState(0);

  useLayoutEffect(() => {
    void attempt;
    if (visit.aborted || !ownsDocumentRoute(companyId, documentId)) return;
    // Remember the requested URL, not its contents. Even a pending deep
    // link must be read again under its own program on a return visit.
    onSelection?.(companyId, typeof documentId === "number" ? documentId : null);
    if (documentId === "new") return;
    return startRequest<LoadedDocuments>(
      async (request) => {
        const signal = AbortSignal.any([visit, request]);
        if (documentId === null) return { rows: await documentApi.list(companyId, signal) };
        return { record: await documentApi.get(companyId, documentId, signal) };
      },
      (result) => {
        if (!visit.aborted && ownsDocumentRoute(companyId, documentId)) setLoaded(result);
      },
      (error) => {
        if (visit.aborted || !ownsDocumentRoute(companyId, documentId)) return;
        if (error instanceof ApiError && [400, 401, 403, 404, 502].includes(error.status))
          onSelection?.(companyId, null);
        setLoaded({ error: documentError(error) });
      },
    );
  }, [companyId, documentId, attempt, onSelection, visit]);

  function navigate(next: DocumentSelection["documentId"]) {
    if (!visit.aborted && ownsDocumentRoute(companyId, documentId)) selectDocument(companyId, next);
  }

  return (
    <section aria-labelledby={titleId} className="space-y-4 rounded-lg border p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 id={titleId} className="font-semibold text-base">
          {documentId === "new" ? t("New document") : t("Documents")}
        </h2>
        {documentId === null ? (
          <Button size="sm" onClick={() => navigate("new")}>
            <Plus />
            {t("New document")}
          </Button>
        ) : (
          <Button variant="outline" size="sm" onClick={() => navigate(null)}>
            <ArrowLeft />
            {t("Back to program")}
          </Button>
        )}
      </div>
      {documentId !== "new" && !loaded && <p role="status">{t("Loading…")}</p>}
      {loaded && "error" in loaded && (
        <div className="flex flex-wrap items-center gap-3">
          <FieldError>{loaded.error}</FieldError>
          <Button
            variant="outline"
            size="sm"
            onClick={() => {
              setLoaded(null);
              setAttempt((n) => n + 1);
            }}
          >
            {t("Reload")}
          </Button>
        </div>
      )}
      {loaded &&
        "rows" in loaded &&
        (loaded.rows.length > 0 ? (
          <ul className="divide-y">
            {loaded.rows.map(({ id, title }) => (
              <li key={id} className="py-1">
                <Button variant="ghost" className="h-auto whitespace-normal text-start" onClick={() => navigate(id)}>
                  {title}
                </Button>
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-muted-foreground">{t("No documents yet.")}</p>
        ))}
      {documentId === "new" && <DocumentEditor companyId={companyId} documentId={documentId} visit={visit} />}
      {typeof documentId === "number" && loaded && "record" in loaded && (
        <DocumentEditor companyId={companyId} documentId={documentId} initial={loaded.record} visit={visit} />
      )}
    </section>
  );
}

type Action = "save" | "download";

type MarkdownEdit = { start: number; end: number; inputType?: string; pasted?: string };

function displayedMarkdown(raw: string) {
  return raw.replace(/\r\n?/g, "\n");
}

// Each CRLF occupies two positions in storage but one in the textarea.
function rawMarkdownOffset(raw: string, offset: number) {
  let index = offset;
  for (const match of raw.matchAll(/\r\n/g)) {
    if (match.index >= index) break;
    index++;
  }
  return index;
}

function applyMarkdownEdit(raw: string, visible: string, edit?: MarkdownEdit) {
  const previous = displayedMarkdown(raw);
  if (!edit && previous === visible) return raw;
  let start = edit ? edit.start : 0;
  let end = edit ? edit.end : previous.length;
  const removed = previous.length - visible.length;
  if (start === end && removed > 0) {
    if (edit?.inputType?.endsWith("Backward")) start = Math.max(0, start - removed);
    if (edit?.inputType?.endsWith("Forward")) end = Math.min(previous.length, end + removed);
  }
  let tail = previous.length - end;
  if (
    !edit ||
    start + tail > visible.length ||
    !visible.startsWith(previous.slice(0, start)) ||
    !visible.endsWith(previous.slice(end))
  ) {
    // Undo, autocorrection, and some IMEs may not supply the actual edit range.
    if (previous === visible) return raw;
    start = 0;
    while (start < previous.length && start < visible.length && previous[start] === visible[start]) start++;
    tail = 0;
    while (
      tail < previous.length - start &&
      tail < visible.length - start &&
      previous[previous.length - tail - 1] === visible[visible.length - tail - 1]
    )
      tail++;
    end = previous.length - tail;
  }

  const replacement = visible.slice(start, visible.length - tail);
  const inserted =
    edit?.pasted !== undefined && displayedMarkdown(edit.pasted) === replacement ? edit.pasted : replacement;
  const head = raw.slice(0, rawMarkdownOffset(raw, start));
  const rest = raw.slice(rawMarkdownOffset(raw, end));
  // If two separate breaks come together, a lone CR followed by LF must
  // not accidentally become one visual break. Use a second CR at that seam.
  const append = (left: string, right: string) => left + (left.endsWith("\r") ? right.replace(/^\n/, "\r") : right);
  return append(append(head, inserted), rest);
}

function DocumentEditor({
  companyId,
  documentId,
  initial,
  visit,
}: {
  companyId: number;
  documentId: number | "new";
  initial?: ProgramDocument;
  visit: AbortSignal;
}) {
  const id = useId();
  const [saved, setSaved] = useState(initial);
  const [historyOpen, setHistoryOpen] = useState(false);
  const [busy, setBusy] = useState<Action | null>(null);
  const [saveError, setSaveError] = useState<string | null>(null);
  const [downloadError, setDownloadError] = useState<string | null>(null);
  const [success, setSuccess] = useState(false);
  const titleInput = useRef<HTMLInputElement>(null);
  const editor = useRef<HTMLTextAreaElement>(null);
  const rawMarkdown = useRef(initial?.markdown ?? "");
  const markdownEdit = useRef<MarkdownEdit | undefined>(undefined);
  const pending = useRef<AbortController | null>(null);

  function isCurrent(signal: AbortSignal) {
    return !signal.aborted && ownsDocumentRoute(companyId, documentId);
  }

  useLayoutEffect(() => {
    const textarea = editor.current;
    if (!textarea) return;
    // React's synthetic beforeinput does not expose every native edit kind.
    function beforeInput(this: HTMLTextAreaElement, event: InputEvent) {
      if (event.inputType === "insertFromPaste" && markdownEdit.current?.pasted !== undefined) return;
      const { selectionStart: start, selectionEnd: end } = this;
      markdownEdit.current = { start, end, inputType: event.inputType };
    }
    textarea.addEventListener("beforeinput", beforeInput);
    return () => {
      textarea.removeEventListener("beforeinput", beforeInput);
      pending.current?.abort();
    };
  }, []);

  async function run(action: Action, request: (signal: AbortSignal) => Promise<void>) {
    if (pending.current || !isCurrent(visit)) return;
    const controller = new AbortController();
    const signal = AbortSignal.any([visit, controller.signal]);
    pending.current = controller;
    setBusy(action);
    if (action === "save") {
      setSaveError(null);
      setSuccess(false);
    } else {
      setDownloadError(null);
    }
    try {
      await request(signal);
    } catch (error) {
      if (isCurrent(signal)) {
        const message = documentError(error);
        if (action === "save") setSaveError(message);
        else setDownloadError(message);
      }
    } finally {
      if (isCurrent(signal)) {
        pending.current = null;
        setBusy(null);
      }
    }
  }

  function applySaved(result: ProgramDocument) {
    if (!titleInput.current || !editor.current) return;
    titleInput.current.value = result.title;
    rawMarkdown.current = result.markdown;
    markdownEdit.current = undefined;
    editor.current.value = displayedMarkdown(result.markdown);
    setSaved(result);
    setHistoryOpen(false);
    setSuccess(true);
  }

  function restore(source: ProgramDocument) {
    if (!saved || !titleInput.current || !ownsDocumentRoute(companyId, documentId)) return;
    const dirty = saved.title !== titleInput.current.value || saved.markdown !== rawMarkdown.current;
    const question = t("Restore revision #{revision} as a new revision?", { revision: source.revision });
    if (!window.confirm(dirty ? `${question}\n${t("Discard unsaved changes?")}` : question)) return;
    void run("save", async (signal) => {
      const result = await documentApi.restore(saved, source, signal);
      if (isCurrent(signal)) applySaved(result);
    });
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const title = titleInput.current;
    const markdown = editor.current;
    if (!title || !markdown) return;

    rawMarkdown.current = applyMarkdownEdit(rawMarkdown.current, markdown.value);
    const input = { title: title.value, markdown: rawMarkdown.current };
    void run("save", async (signal) => {
      const result =
        documentId === "new"
          ? await documentApi.create(companyId, input, signal)
          : saved &&
            (await documentApi.update(companyId, documentId, { ...input, expected_revision: saved.revision }, signal));
      if (!result || !isCurrent(signal)) return;
      if (documentId === "new") {
        selectDocument(companyId, result.id);
      } else {
        applySaved(result);
      }
    });
  }

  function download() {
    if (documentId === "new") return;
    void run("download", async (signal) => {
      const blob = await documentApi.download(companyId, documentId, signal);
      if (!isCurrent(signal)) return;
      const link = document.createElement("a");
      const url = URL.createObjectURL(blob);
      link.href = url;
      link.download = `document-${documentId}.md`;
      document.body.append(link);
      try {
        link.click();
      } finally {
        link.remove();
        window.setTimeout(() => URL.revokeObjectURL(url), 1000);
      }
    });
  }

  return (
    <form className="space-y-4" aria-busy={busy !== null} method="post" autoComplete="off" onSubmit={submit}>
      <fieldset disabled={busy !== null}>
        <FieldGroup>
          <Field>
            <FieldLabel htmlFor={`${id}-title`}>{t("Title")}</FieldLabel>
            <Input
              ref={titleInput}
              id={`${id}-title`}
              name="title"
              defaultValue={initial?.title}
              required
              onInput={() => setSuccess(false)}
            />
          </Field>
          <Field>
            <FieldLabel htmlFor={`${id}-markdown`}>{t("Markdown")}</FieldLabel>
            <Textarea
              ref={editor}
              id={`${id}-markdown`}
              name="markdown"
              className="min-h-48 font-mono"
              defaultValue={initial?.markdown}
              rows={8}
              spellCheck={false}
              autoCapitalize="off"
              onInput={(event) => {
                const visible = event.currentTarget.value;
                const history = ["historyUndo", "historyRedo"].includes(event.nativeEvent.inputType);
                // Native history restores textarea text, not the original CR/CRLF bytes.
                rawMarkdown.current =
                  history && saved && displayedMarkdown(saved.markdown) === visible
                    ? saved.markdown
                    : applyMarkdownEdit(rawMarkdown.current, visible, markdownEdit.current);
                markdownEdit.current = undefined;
                setSuccess(false);
              }}
              onPaste={(event) => {
                const { selectionStart: start, selectionEnd: end } = event.currentTarget;
                markdownEdit.current = { start, end, pasted: event.clipboardData.getData("text/plain") };
              }}
            />
          </Field>
        </FieldGroup>
      </fieldset>
      {saveError && <FieldError>{saveError}</FieldError>}
      {downloadError && <FieldError>{downloadError}</FieldError>}
      {success && <p role="status">{t("Document saved.")}</p>}
      <div className="flex flex-wrap gap-2">
        <Button type="submit" disabled={busy !== null}>
          {busy === "save" ? t("Saving…") : t("Save")}
        </Button>
        {saved && (
          <Button type="button" variant="outline" disabled={busy !== null} onClick={download}>
            <Download />
            {t("Download Markdown")}
          </Button>
        )}
        {saved && saved.revision > 1 && (
          <Button
            type="button"
            variant="outline"
            disabled={busy !== null}
            aria-expanded={historyOpen}
            onClick={() => setHistoryOpen(!historyOpen)}
          >
            <History />
            {t("Revision history")}
          </Button>
        )}
      </div>
      {saved && historyOpen && (
        <fieldset disabled={busy !== null} className="min-w-0">
          <DocumentHistory current={saved} onRestore={restore} visit={visit} />
        </fieldset>
      )}
    </form>
  );
}
