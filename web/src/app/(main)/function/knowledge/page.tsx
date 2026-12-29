"use client";

import { type ChangeEvent, useLayoutEffect, useRef, useState } from "react";

import { Plus } from "lucide-react";

import { Markdown } from "@/components/markdown";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { t } from "@/i18n";
import { ApiError } from "@/lib/api-fetch";
import { httpHref } from "@/lib/http-href";
import {
  type KnowledgeCatalog,
  type KnowledgeInput,
  type KnowledgeNote,
  KnowledgeTransferError,
  knowledgeApi,
} from "@/lib/knowledge";

import { KnowledgeProposals } from "./knowledge-proposals";
import { NoteEditor } from "./note-editor";

type Panel =
  | { mode: "loading" | "failed"; id: number }
  | { mode: "read" | "edit"; id: number; note: KnowledgeNote }
  | { mode: "new" | "proposals"; id?: undefined };

function downloadKnowledge(blob: Blob) {
  const link = document.createElement("a");
  const url = URL.createObjectURL(blob);
  link.href = url;
  link.download = "knowledge.json";
  try {
    document.body.append(link);
    link.click();
  } finally {
    link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  }
}

function transferError(reason: unknown, operation: "export" | "import") {
  if (reason instanceof ApiError && reason.status === 403) return t("Denied");
  if (reason instanceof ApiError && reason.status === 503) return t("Document storage is unavailable. Try again.");
  if (reason instanceof KnowledgeTransferError) {
    if (reason.status === 413) {
      return reason.note
        ? t("Note {n} exceeds the 2 MiB limit.", { n: reason.note })
        : t("The knowledge JSON exceeds the 32 MiB limit.");
    }
    if (reason.status === 422 && reason.note) {
      return t("Note {n} may contain credentials. Remove them before transferring notes.", { n: reason.note });
    }
    if (operation === "import" && reason.status === 400) {
      return reason.note
        ? t("Note {n}: invalid title, tags, content or links.", { n: reason.note })
        : t("Invalid knowledge JSON. Expected version 1 and a notes array.");
    }
  }
  return operation === "export" ? t("Knowledge export failed.") : t("Knowledge import failed.");
}

export default function KnowledgePage() {
  const [q, setQ] = useState("");
  const [tag, setTag] = useState("");
  const [tags, setTags] = useState<string[]>([]);
  const [notes, setNotes] = useState<KnowledgeCatalog["notes"] | null>(null);
  const [failed, setFailed] = useState(false);
  const [reload, setReload] = useState(0);
  const [panel, setPanel] = useState<Panel | null>(null);
  const [noteBusy, setNoteBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [transfer, setTransfer] = useState<{ kind: "pending" | "done" | "error"; message: string } | null>(null);
  const active = useRef<AbortController | null>(null);
  const importFile = useRef<HTMLInputElement>(null);
  const busy = noteBusy || transfer?.kind === "pending";
  const switchingDisabled = busy || panel?.mode === "edit" || panel?.mode === "new" || panel?.mode === "proposals";
  const transferDisabled = switchingDisabled || panel?.mode === "loading";

  useLayoutEffect(() => {
    void reload;
    const controller = new AbortController();
    setNotes(null);
    setFailed(false);
    void knowledgeApi.list(q, tag, controller.signal).then(
      (catalog) => {
        if (controller.signal.aborted) return;
        setNotes(catalog.notes);
        setTags(catalog.tags);
      },
      () => {
        if (!controller.signal.aborted) setFailed(true);
      },
    );
    return () => controller.abort();
  }, [q, tag, reload]);

  useLayoutEffect(() => () => active.current?.abort(), []);

  function open(target: number | "new" | "proposals" | null) {
    if (switchingDisabled) return;
    active.current?.abort();
    active.current = null;
    setError(null);
    if (typeof target !== "number") {
      setPanel(target ? { mode: target } : null);
      return;
    }

    const id = target;
    setPanel({ mode: "loading", id });
    const controller = new AbortController();
    active.current = controller;
    void knowledgeApi.get(id, controller.signal).then(
      (note) => {
        if (controller.signal.aborted) return;
        active.current = null;
        setPanel({ mode: "read", id, note });
      },
      () => {
        if (controller.signal.aborted) return;
        active.current = null;
        setPanel({ mode: "failed", id });
      },
    );
  }

  async function mutate<T>(request: (signal: AbortSignal) => Promise<T>, finish: (value: T) => void) {
    if (active.current) return;
    const controller = new AbortController();
    active.current = controller;
    setNoteBusy(true);
    setError(null);
    try {
      const result = await request(controller.signal);
      if (controller.signal.aborted) return;
      finish(result);
      setReload((n) => n + 1);
    } catch (reason) {
      if (controller.signal.aborted) return;
      setError(
        reason instanceof ApiError && reason.status === 409
          ? t("This note changed. Close it and reopen to load the latest version.")
          : t("Note request failed."),
      );
    } finally {
      if (!controller.signal.aborted) {
        active.current = null;
        setNoteBusy(false);
      }
    }
  }

  function save(input: KnowledgeInput) {
    if (!panel || (panel.mode !== "new" && panel.mode !== "edit")) return;
    const note = panel.mode === "edit" ? panel.note : null;
    void mutate(
      (signal) => (note ? knowledgeApi.update(note, input, signal) : knowledgeApi.create(input, signal)),
      (saved) => setPanel({ mode: "read", id: saved.id, note: saved }),
    );
  }

  function remove(note: KnowledgeNote) {
    if (active.current || !window.confirm(t("Delete this note and reject any pending edits to it?"))) return;
    void mutate(
      (signal) => knowledgeApi.remove(note, signal),
      () => setPanel(null),
    );
  }

  async function runTransfer(operation: "export" | "import", request: (signal: AbortSignal) => Promise<string>) {
    if (transferDisabled || active.current) return;
    const controller = new AbortController();
    active.current = controller;
    setTransfer({ kind: "pending", message: operation === "export" ? t("Exporting…") : t("Importing…") });
    try {
      const message = await request(controller.signal);
      if (!controller.signal.aborted) setTransfer({ kind: "done", message });
    } catch (reason) {
      if (controller.signal.aborted) return;
      if (reason instanceof DOMException && reason.name === "AbortError") {
        setTransfer(null);
        return;
      }
      setTransfer({ kind: "error", message: transferError(reason, operation) });
    } finally {
      if (!controller.signal.aborted) active.current = null;
    }
  }

  function exportNotes() {
    void runTransfer("export", async (signal) => {
      const blob = await knowledgeApi.exportNotes(signal);
      if (!signal.aborted) downloadKnowledge(blob);
      return t("Knowledge JSON is ready.");
    });
  }

  function importNotes(event: ChangeEvent<HTMLInputElement>) {
    const file = event.currentTarget.files?.[0];
    event.currentTarget.value = "";
    if (!file || transferDisabled || active.current) return;
    if (
      !window.confirm(
        t(
          "Add these notes to the knowledge base? Existing notes are kept. Importing the same file again creates copies.",
        ),
      )
    ) {
      return;
    }
    void runTransfer("import", async (signal) => {
      const imported = await knowledgeApi.importNotes(file, signal);
      if (!signal.aborted) {
        setQ("");
        setTag("");
        setReload((n) => n + 1);
      }
      return t("Imported notes: {n}.", { n: imported });
    });
  }

  const options = tag && !tags.includes(tag) ? [...tags, tag] : tags;
  return (
    <div className="space-y-5 text-sm [overflow-wrap:anywhere]">
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div className="space-y-1">
          <h1 className="font-semibold text-xl tracking-tight">{t("Knowledge base")}</h1>
          <p className="text-muted-foreground">{t("Notes shared across all programs.")}</p>
        </div>
        <div className="flex flex-wrap gap-2">
          <Button type="button" variant="outline" disabled={switchingDisabled} onClick={() => open("proposals")}>
            {t("AI proposals")}
          </Button>
          <Button type="button" variant="outline" disabled={transferDisabled} onClick={exportNotes}>
            {t("Export JSON")}
          </Button>
          <Button
            type="button"
            variant="outline"
            disabled={transferDisabled}
            onClick={() => importFile.current?.click()}
          >
            {t("Import JSON")}
          </Button>
          <input
            ref={importFile}
            type="file"
            accept=".json,application/json"
            aria-label={t("Knowledge JSON file")}
            hidden
            disabled={transferDisabled}
            onChange={importNotes}
          />
          <Button type="button" disabled={switchingDisabled} onClick={() => open("new")}>
            <Plus />
            {t("New note")}
          </Button>
        </div>
      </header>
      {transfer && (
        <p
          role={transfer.kind === "error" ? "alert" : "status"}
          className={transfer.kind === "error" ? "text-destructive" : ""}
        >
          {transfer.message}
        </p>
      )}

      <div className={panel ? "grid items-start gap-4 lg:grid-cols-[minmax(0,1fr)_minmax(0,2fr)]" : "space-y-4"}>
        <section aria-label={t("Notes")} className="min-w-0 space-y-3">
          <div className="flex flex-wrap items-center gap-2">
            <Input
              className="min-w-32 flex-1"
              type="search"
              aria-label={t("Search notes")}
              placeholder={t("Search notes")}
              disabled={transfer?.kind === "pending"}
              value={q}
              onChange={(event) => setQ(event.currentTarget.value)}
            />
            <NativeSelect
              className="max-w-full"
              aria-label={t("Filter by tag")}
              disabled={transfer?.kind === "pending"}
              value={tag}
              onChange={(event) => setTag(event.currentTarget.value)}
            >
              <NativeSelectOption value="">{t("All tags")}</NativeSelectOption>
              {options.map((name) => (
                <NativeSelectOption key={name} value={name}>
                  {name}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </div>
          {failed && (
            <div className="flex flex-wrap items-center gap-2">
              <p role="alert">{t("Notes could not be loaded.")}</p>
              <Button variant="outline" onClick={() => setReload((n) => n + 1)}>
                {t("Reload notes")}
              </Button>
            </div>
          )}
          {!failed && !notes && <p role="status">{t("Loading notes…")}</p>}
          {!!notes?.length && (
            <ul className="divide-y rounded-lg border">
              {notes.map((note) => (
                <li key={note.id} className="space-y-1 p-2">
                  <Button
                    type="button"
                    variant={note.id === panel?.id ? "secondary" : "ghost"}
                    aria-pressed={note.id === panel?.id}
                    disabled={switchingDisabled}
                    className="h-auto w-full justify-start whitespace-normal py-1.5 text-start [overflow-wrap:anywhere]"
                    onClick={() => open(note.id)}
                  >
                    {note.title}
                  </Button>
                  <NoteTags tags={note.tags} />
                </li>
              ))}
            </ul>
          )}
          {notes?.length === 0 && (
            <p role="status" className="rounded-lg border border-dashed p-6 text-center text-muted-foreground">
              {q.trim() || tag ? t("No notes match these filters.") : t("No notes yet.")}
            </p>
          )}
        </section>

        {panel?.mode === "proposals" && (
          <KnowledgeProposals
            onClose={() => {
              setPanel(null);
              setReload((n) => n + 1);
            }}
            onAccept={(note) => {
              setPanel({ mode: "read", id: note.id, note });
              setReload((n) => n + 1);
            }}
          />
        )}
        {(panel?.mode === "loading" || panel?.mode === "failed") && (
          <section aria-label={t("Note")} className="min-w-0 space-y-3 rounded-lg border p-4">
            {panel.mode === "loading" ? (
              <p role="status">{t("Loading note…")}</p>
            ) : (
              <>
                <p role="alert">{t("Note could not be loaded.")}</p>
                <Button variant="outline" onClick={() => open(panel.id)}>
                  {t("Reload note")}
                </Button>
              </>
            )}
            <Button variant="ghost" onClick={() => open(null)}>
              {t("Close note")}
            </Button>
          </section>
        )}
        {panel?.mode === "read" && (
          <section aria-label={t("Note")} className="min-w-0 space-y-4 rounded-lg border p-4">
            <header className="space-y-2">
              <h2 className="font-semibold text-base">{panel.note.title}</h2>
              <NoteTags tags={panel.note.tags} />
            </header>
            <Markdown text={panel.note.content} allowLocalImages={false} />
            {panel.note.links.length > 0 && (
              <div className="space-y-2 border-t pt-3">
                <h3 className="font-medium">{t("Links")}</h3>
                <ul className="space-y-2">
                  {panel.note.links.map(({ url, description }, i) => {
                    const href = httpHref(url);
                    return (
                      // Link rows have no independent IDs, and equal addresses may have different descriptions.
                      // biome-ignore lint/suspicious/noArrayIndexKey: The read-only links cannot be reordered here.
                      <li key={i}>
                        <p className="whitespace-pre-wrap">{description}</p>
                        {href ? (
                          <a
                            className="text-primary underline underline-offset-2"
                            href={href}
                            target="_blank"
                            rel="noreferrer"
                          >
                            {url}
                          </a>
                        ) : (
                          <p>{url}</p>
                        )}
                      </li>
                    );
                  })}
                </ul>
              </div>
            )}
            <div className="flex flex-wrap gap-2">
              <Button
                disabled={busy}
                onClick={() => {
                  setError(null);
                  setPanel({ ...panel, mode: "edit" });
                }}
              >
                {t("Edit note")}
              </Button>
              <Button variant="destructive" disabled={busy} onClick={() => remove(panel.note)}>
                {t("Delete note")}
              </Button>
              <Button variant="ghost" disabled={busy} onClick={() => open(null)}>
                {t("Close note")}
              </Button>
            </div>
            {error && (
              <p role="alert" className="text-destructive">
                {error}
              </p>
            )}
            {noteBusy && <p role="status">{t("Deleting…")}</p>}
          </section>
        )}
        {(panel?.mode === "edit" || panel?.mode === "new") && (
          <NoteEditor
            key={panel.id ?? "new"}
            note={panel.mode === "edit" ? panel.note : undefined}
            busy={busy}
            error={error}
            onSave={save}
            onCancel={() => {
              setError(null);
              setPanel(panel.mode === "edit" ? { ...panel, mode: "read" } : null);
            }}
          />
        )}
      </div>
    </div>
  );
}

function NoteTags({ tags }: { tags: string[] }) {
  return tags.length ? (
    <ul aria-label={t("Tags")} className="flex flex-wrap gap-1">
      {tags.map((tag) => (
        <li key={tag} className="max-w-full rounded-md bg-muted px-2 py-0.5 text-muted-foreground text-xs">
          {tag}
        </li>
      ))}
    </ul>
  ) : null;
}
