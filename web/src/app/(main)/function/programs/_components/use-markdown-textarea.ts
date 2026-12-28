import { type ChangeEvent, type ClipboardEvent, useRef } from "react";

const normalize = (text: string) => text.replace(/\r\n?/g, "\n");

// Textareas normalize line endings to LF. Preserve the stored bytes when an
// edit is undone, and the clipboard bytes when the entire field is replaced.
export function useMarkdownTextarea(saved: string | undefined, apply: (text: string) => void, readOnly: boolean) {
  const fullPaste = useRef<string | undefined>(undefined);
  return {
    onPaste(event: ClipboardEvent<HTMLTextAreaElement>) {
      if (readOnly) return;
      const { value, selectionStart, selectionEnd } = event.currentTarget;
      const pasted =
        selectionStart === 0 && selectionEnd === value.length ? event.clipboardData.getData("text/plain") : undefined;
      fullPaste.current = pasted;
      // Changing only line endings leaves the DOM value unchanged, so there
      // may be no onChange event to deliver that explicit edit.
      if (pasted && normalize(pasted) === value) {
        event.preventDefault();
        fullPaste.current = undefined;
        apply(pasted);
      }
    },
    onChange(event: ChangeEvent<HTMLTextAreaElement>) {
      const value = event.currentTarget.value;
      const original = fullPaste.current ?? saved;
      fullPaste.current = undefined;
      apply(original !== undefined && normalize(original) === value ? original : value);
    },
    readOnly,
  };
}
