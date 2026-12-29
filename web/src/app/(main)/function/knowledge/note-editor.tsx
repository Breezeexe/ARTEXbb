import { type FormEvent, useId, useRef, useState } from "react";

import { Plus } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { httpHref } from "@/lib/http-href";
import type { KnowledgeInput, KnowledgeNote } from "@/lib/knowledge";

import { useMarkdownTextarea } from "../programs/_components/use-markdown-textarea";

export function NoteEditor({
  note,
  busy,
  error,
  onSave,
  onCancel,
}: {
  note?: KnowledgeNote;
  busy: boolean;
  error: string | null;
  onSave: (input: KnowledgeInput) => void;
  onCancel: () => void;
}) {
  const id = useId();
  const nextLink = useRef(note?.links.length ?? 0);
  const [title, setTitle] = useState(note?.title ?? "");
  const [tags, setTags] = useState(note?.tags.join(", ") ?? "");
  const [content, setContent] = useState(note?.content ?? "");
  const [links, setLinks] = useState(() => (note?.links ?? []).map((link, key) => ({ ...link, key })));
  const markdown = useMarkdownTextarea(note?.content, setContent, busy);
  const [validation, setValidation] = useState<string | null>(null);

  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    if (!title.trim()) {
      setValidation(t("Enter a title."));
      return;
    }
    const addresses = links.map(({ url, description }) => ({ url: url.trim(), description }));
    if (
      addresses.some(({ url, description }) => {
        const href = /^https?:\/\//i.test(url) && httpHref(url);
        if (!href || !description.trim()) return true;
        const parsed = new URL(href);
        return !!(parsed.username || parsed.password);
      })
    ) {
      setValidation(t("Every link needs an HTTP or HTTPS address and a description."));
      return;
    }
    setValidation(null);
    onSave({
      title,
      tags: [
        ...new Set(
          tags
            .split(",")
            .map((tag) => tag.trim())
            .filter(Boolean),
        ),
      ],
      content,
      links: addresses,
    });
  }

  return (
    <form onSubmit={save} className="space-y-4 rounded-lg border p-4">
      <h2 className="font-semibold">{note ? t("Edit note") : t("New note")}</h2>
      <fieldset disabled={busy} className="min-w-0 space-y-4">
        <div className="space-y-1">
          <label htmlFor={`${id}-title`}>{t("Title")}</label>
          <Input id={`${id}-title`} required value={title} onChange={(event) => setTitle(event.currentTarget.value)} />
        </div>
        <div className="space-y-1">
          <label htmlFor={`${id}-tags`}>{t("Tags")}</label>
          <Input
            id={`${id}-tags`}
            aria-describedby={`${id}-tags-help`}
            value={tags}
            onChange={(event) => setTags(event.currentTarget.value)}
          />
          <p id={`${id}-tags-help`} className="text-muted-foreground text-xs">
            {t("Separate tags with commas.")}
          </p>
        </div>
        <div className="space-y-1">
          <label htmlFor={`${id}-content`}>{t("Content")}</label>
          <Textarea id={`${id}-content`} className="min-h-36 font-mono" value={content} {...markdown} />
        </div>
        <fieldset className="min-w-0 space-y-3">
          <legend className="font-medium">{t("Links")}</legend>
          {links.map(({ key, url, description }, index) => (
            <div key={key} className="space-y-2 rounded-md border p-3">
              <div className="space-y-1">
                <label htmlFor={`${id}-url-${key}`}>{t("Link URL {n}", { n: index + 1 })}</label>
                <Input
                  id={`${id}-url-${key}`}
                  type="url"
                  placeholder="https://"
                  required
                  value={url}
                  onChange={(event) => {
                    const value = event.currentTarget.value;
                    setLinks((current) => current.map((link) => (link.key === key ? { ...link, url: value } : link)));
                  }}
                />
              </div>
              <div className="space-y-1">
                <label htmlFor={`${id}-description-${key}`}>{t("Link description {n}", { n: index + 1 })}</label>
                <Textarea
                  id={`${id}-description-${key}`}
                  required
                  value={description}
                  onChange={(event) => {
                    const value = event.currentTarget.value;
                    setLinks((current) =>
                      current.map((link) => (link.key === key ? { ...link, description: value } : link)),
                    );
                  }}
                />
              </div>
              <Button
                variant="ghost"
                size="sm"
                type="button"
                onClick={() => setLinks((current) => current.filter((link) => link.key !== key))}
              >
                {t("Remove link {n}", { n: index + 1 })}
              </Button>
            </div>
          ))}
          <Button
            variant="outline"
            size="sm"
            type="button"
            onClick={() => {
              const key = nextLink.current++;
              setLinks((current) => [...current, { key, url: "", description: "" }]);
            }}
          >
            <Plus />
            {t("Add link")}
          </Button>
        </fieldset>
        <div className="flex flex-wrap gap-2">
          <Button type="submit">{t("Save")}</Button>
          <Button type="button" variant="outline" onClick={onCancel}>
            {t("Cancel")}
          </Button>
        </div>
      </fieldset>
      {(validation ?? error) && (
        <p role="alert" className="text-destructive">
          {validation ?? error}
        </p>
      )}
      {busy && <p role="status">{t("Saving…")}</p>}
    </form>
  );
}
