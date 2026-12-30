import { act, createElement, useSyncExternalStore } from "react";

import { JSDOM } from "jsdom";

import { createCodexAccount } from "@/app/(main)/system/llm/_state/codex-account";
import { getToken, setToken } from "@/lib/auth";
import { NAVIGATION_EVENT } from "@/lib/navigation";
import { selectDocument } from "@/lib/program-route";

import { ProgramDocuments } from "./program-documents.tsx";
import assert from "node:assert/strict";
import { test } from "node:test";

const route = "/function/programs?company=1";
const collection = "/api/programs/1/documents";
const markdown = "  # Первая строка\r\n\r\n[Пример](https://example.invalid/a)\r\n";
const edited =
  '  # Правка\n\n[Вторая ссылка](https://example.invalid/b)\n\n<img src="https://example.invalid/track">\n';

function installGlobals(values) {
  const originals = Object.keys(values).map((name) => [name, Object.getOwnPropertyDescriptor(globalThis, name)]);
  for (const [name, value] of Object.entries(values)) {
    Object.defineProperty(globalThis, name, { value, writable: true, configurable: true });
  }
  return () => {
    for (const [name, original] of originals) {
      if (original) Object.defineProperty(globalThis, name, original);
      else Reflect.deleteProperty(globalThis, name);
    }
  };
}

async function setup(t, respond) {
  const { window } = new JSDOM("<div id='root'></div>", { url: `https://app.test${route}` });
  const { document } = window;
  const restore = installGlobals({
    window,
    document,
    Event: window.Event,
    HTMLInputElement: window.HTMLInputElement,
    HTMLTextAreaElement: window.HTMLTextAreaElement,
    IS_REACT_ACT_ENVIRONMENT: true,
    fetch: respond,
  });
  const { createRoot } = await import("react-dom/client");
  const container = document.querySelector("#root");
  let root = createRoot(container);

  function subscribe(notify) {
    window.addEventListener(NAVIGATION_EVENT, notify);
    window.addEventListener("popstate", notify);
    return () => {
      window.removeEventListener(NAVIGATION_EVENT, notify);
      window.removeEventListener("popstate", notify);
    };
  }

  function Workspace() {
    const search = useSyncExternalStore(subscribe, () => window.location.search);
    const params = new URLSearchParams(search);
    const companyId = Number(params.get("company"));
    const selection = params.get("document");
    const documentId = selection === "new" ? selection : Number(selection) || null;
    return createElement(ProgramDocuments, { companyId, documentId });
  }

  t.after(async () => {
    await act(() => root.unmount());
    window.close();
    restore();
  });
  await act(() => root.render(createElement(Workspace)));

  async function reload() {
    await act(() => root.unmount());
    root = createRoot(container);
    await act(() => root.render(createElement(Workspace)));
  }

  async function click(label) {
    const button = Array.from(document.querySelectorAll("button")).find((item) => item.textContent.trim() === label);
    assert.ok(button, `button: ${label}`);
    assert.equal(button.disabled, false);
    await act(() => button.click());
  }

  async function open(path) {
    await act(() => {
      window.history.pushState(null, "", path);
      window.dispatchEvent(new window.Event(NAVIGATION_EVENT));
    });
  }

  function field(label) {
    const found = Array.from(document.querySelectorAll("label")).find((item) => item.textContent === label)?.control;
    assert.ok(found, `field: ${label}`);
    return found;
  }

  async function enter(label, value, paste = false, range, inputType = paste ? "insertFromPaste" : "insertText") {
    const control = field(label);
    const before = control.value;
    const [start, end] = range ?? [0, before.length];
    await act(() => {
      control.setSelectionRange(start, end);
      if (paste) {
        const event = new window.Event("paste", { bubbles: true, cancelable: true });
        Object.defineProperty(event, "clipboardData", { value: { getData: () => value } });
        control.dispatchEvent(event);
      }
      control.dispatchEvent(new window.InputEvent("beforeinput", { bubbles: true, cancelable: true, inputType }));
      control.value = before.slice(0, start) + value + before.slice(end);
      control.dispatchEvent(new window.InputEvent("input", { bubbles: true, inputType }));
    });
  }

  async function select(label, revision) {
    const control = field(label);
    await act(() => {
      control.value = String(revision);
      control.dispatchEvent(new window.Event("change", { bubbles: true }));
    });
    assert.equal(control.value, String(revision));
  }

  return { window, document, click, open, field, enter, select, reload };
}

const versions = [
  { title: "Заметка", markdown },
  { title: "Заметка", markdown: markdown.replace("Первая", "Вторая") },
  { title: "Итог", markdown: edited },
].map((row, i) => ({ ...row, company_id: 1, id: 42, revision: i + 1 }));

test("the operator can compare two saved revisions without changing the open editor or the document", async (t) => {
  const writes = [];
  const { click, open, field, enter, select, document } = await setup(t, async (path, init) => {
    if (init.method && init.method !== "GET") writes.push(path);
    if (path === collection) return Response.json([]);
    if (path === `${collection}/42`) return Response.json(versions[2]);
    const match = path.match(/^\/api\/programs\/1\/documents\/42\/revisions\/([123])$/);
    assert.ok(match);
    return Response.json(versions[Number(match[1]) - 1]);
  });

  await open(`${route}&document=42`);
  await enter("Markdown", "Несохранённый текст");
  await click("Revision history");
  assert.equal(field("From revision").value, "2");
  assert.equal(field("To revision").value, "3");
  const changes = (tag) => Array.from(document.querySelectorAll(tag), (el) => el.textContent).join("");
  assert.match(changes("del"), /Заметка/);
  assert.match(changes("ins"), /Итог/);
  assert.match(changes("ins"), /<img src/);
  assert.equal(document.querySelector("img, a"), null, "saved Markdown must remain inert");

  await select("From revision", 1);
  await select("To revision", 2);
  assert.match(changes("del"), /# Первая строка/);
  assert.match(changes("ins"), /# Вторая строка/);
  assert.doesNotMatch(changes("del") + changes("ins"), /Пример|Итог|<img/, "unchanged lines are not edits");
  await click("Revision history");
  assert.equal(document.querySelector("del, ins"), null);
  assert.equal(field("Markdown").value, "Несохранённый текст");
  assert.deepEqual(writes, []);
});

test("large comparisons keep shared lines out of both additions and deletions", async (t) => {
  const body = (label) =>
    `# Общее\n${Array.from({ length: 501 }, (_, i) => `${label} ${i}\nСохранилось ${i}\n`).join("")}`;
  const { click, open, document } = await setup(t, async (path) => {
    if (path === collection) return Response.json([]);
    if (path.endsWith("/revisions/1")) return Response.json({ ...versions[0], markdown: body("Старое") });
    return Response.json({ ...versions[1], markdown: body("Новое") });
  });
  await open(`${route}&document=42`);
  await click("Revision history");
  const changedText = (tag) => Array.from(document.querySelectorAll(tag), (node) => node.textContent).join("");
  await click("Load more");
  assert.equal(changedText("del").match(/Старое/g)?.length, 501);
  assert.equal(changedText("ins").match(/Новое/g)?.length, 501);
  assert.equal(/Общее|Сохранилось/.test(changedText("del") + changedText("ins")), false);
  assert.equal(document.querySelector("pre:last-of-type").textContent.match(/Сохранилось/g)?.length, 501);
});

test("moving one line in a large rewrite does not hide a shared block in either direction", async (t) => {
  const shared = Array.from({ length: 501 }, (_, i) => `Общая строка ${i}\n`).join("");
  const before = `Перенос\n${shared}${"Было\n".repeat(501)}`;
  const after = `${shared}${"Стало\n".repeat(501)}Перенос\n`;
  const { click, open, select, document } = await setup(t, async (path) => {
    if (path === collection) return Response.json([]);
    if (path.endsWith("/revisions/1")) return Response.json({ ...versions[0], markdown: before });
    return Response.json({ ...versions[1], markdown: after });
  });
  await open(`${route}&document=42`);
  await click("Revision history");
  function check(removed, added) {
    const text = (tag) => Array.from(document.querySelectorAll(tag), (node) => node.textContent).join("");
    assert.ok(text("del").includes(removed));
    assert.ok(text("ins").includes(added));
    assert.equal(text("del").includes("Общая") || text("ins").includes("Общая"), false);
    assert.ok(text("pre").includes(shared));
  }
  check("Было", "Стало");
  await select("From revision", 2);
  await select("To revision", 1);
  check("Стало", "Было");
});

test("cancel keeps the unsaved draft; confirm restores only the selected revision and updates the save base", async (t) => {
  let head = versions[2];
  const writes = [];
  const { click, open, field, enter, select, document, window, reload } = await setup(t, async (path, init) => {
    if (init.method === "POST") {
      writes.push([path, JSON.parse(init.body)]);
      head = { ...versions[0], revision: 4 };
    } else if (init.method === "PUT") {
      const body = JSON.parse(init.body);
      writes.push([path, body]);
      head = { ...head, title: body.title, markdown: body.markdown, revision: 5 };
    } else if (path === collection) return Response.json([]);
    else if (path === `${collection}/42/revisions/1`) return Response.json(versions[0]);
    else if (path === `${collection}/42/revisions/2`) return Response.json(versions[1]);
    return Response.json(head);
  });
  let confirm = false;
  const prompts = [];
  t.mock.method(window, "confirm", (message) => {
    prompts.push(message);
    return confirm;
  });
  await open(`${route}&document=42`);
  await enter("Title", "Новый заголовок");
  await enter("Markdown", "Несохранённый текст");
  await click("Revision history");
  await select("From revision", 1);
  await click("Restore revision #1");
  assert.match(prompts[0], /#1.*unsaved/is);
  assert.deepEqual(writes, []);
  assert.equal(field("Title").value, "Новый заголовок");
  assert.equal(field("Markdown").value, "Несохранённый текст");

  confirm = true;
  await click("Restore revision #1");
  assert.equal(prompts.length, 2);
  assert.deepEqual(writes, [[`${collection}/42/revisions/1/restore`, { expected_revision: 3 }]]);
  assert.equal(window.location.search, "?company=1&document=42");
  assert.equal(document.querySelector("del, ins"), null);
  assert.equal(field("Title").value, "Заметка");
  assert.equal(field("Markdown").value, markdown.replaceAll("\r\n", "\n"));
  await enter("Title", "После восстановления");
  await click("Save");
  assert.deepEqual(writes[1], [`${collection}/42`, { title: "После восстановления", markdown, expected_revision: 4 }]);
  await reload();
  assert.equal(field("Title").value, "После восстановления");
  assert.equal(field("Markdown").value, markdown.replaceAll("\r\n", "\n"));
});

test("a late or mismatched comparison cannot supply a restore; a stale restore keeps the draft", async (t) => {
  const delayed = Promise.withResolvers();
  const pending = [delayed.promise];
  const { click, open, field, enter, select, document, window } = await setup(t, async (path, init) => {
    if (path === collection) return Response.json([]);
    if (path === `${collection}/42`) return Response.json(versions[2]);
    if (init.method === "POST") return Response.json({ error: "Document has changed" }, { status: 409 });
    if (path.endsWith("/2")) {
      return pending.shift() ?? Response.json({ ...versions[1], id: 43, markdown: "Чужой текст" });
    }
    return Response.json(versions[0]);
  });
  t.mock.method(window, "confirm", () => true);
  await open(`${route}&document=42`);
  await enter("Markdown", "Черновик");
  await click("Revision history");
  await select("From revision", 1);
  await act(() => delayed.resolve(Response.json(versions[1])));
  assert.match(document.querySelector("pre:last-of-type del").textContent, /Первая/);
  await click("Restore revision #1");
  assert.match(document.querySelector("[role=alert]").textContent, /document has changed/i);
  assert.equal(field("Markdown").value, "Черновик");
  await select("To revision", 1);
  assert.equal(document.querySelector("ins, del"), null);
  assert.match(document.body.textContent, /No differences/);
  await select("From revision", 2);
  assert.doesNotMatch(document.body.textContent, /Restore revision #|Чужой текст/);
  assert.equal(document.querySelector("ins, del"), null);
});

test("operator saves, reopens and downloads exact saved Markdown during a Codex outage", async (t) => {
  const session = getToken();
  setToken("workspace-fixture");
  t.after(() => setToken(session));
  let saved = null;
  let statusReads = 0;
  const writes = [];
  const nextSaveErrors = [];
  const { window, document, click, open, field, enter, reload } = await setup(t, async (path, init) => {
    const method = init.method ?? "GET";
    assert.equal(init.headers.Authorization, "Bearer workspace-fixture");
    if (path === "/api/codex/account" && method === "GET") {
      statusReads++;
      return Response.json({ error: "fixture-private-provider-error" }, { status: 503 });
    }
    if (method !== "GET") writes.push(method);
    assert.match(path, /^\/api\/programs\/[12]\/documents(?:\/42(?:\/download)?)?$/);
    if (path.startsWith("/api/programs/2/")) {
      return Response.json({ error: "Document not found" }, { status: 404 });
    }
    if (path === collection) {
      if (method === "GET") {
        if (!saved) return Response.json([]);
        const { markdown: _, ...summary } = saved;
        return Response.json([summary]);
      }
      assert.equal(method, "POST");
      assert.deepEqual(JSON.parse(init.body), { title: "Заметка", markdown });
      saved = { id: 42, company_id: 1, title: "Заметка", markdown, revision: 1 };
      return Response.json(saved, { status: 201 });
    }
    if (path.endsWith("/download")) {
      assert.equal(method, "GET");
      return new Response(saved.markdown, { headers: { "Content-Type": "text/markdown; charset=utf-8" } });
    }
    if (method === "GET") return Response.json(saved);
    assert.equal(method, "PUT");
    const { expected_revision, title, markdown: updated } = JSON.parse(init.body);
    assert.equal(expected_revision, saved.revision);
    const failure = nextSaveErrors.shift();
    if (failure) return failure;
    saved = { ...saved, revision: saved.revision + 1, title, markdown: updated };
    return Response.json(saved);
  });

  const account = createCodexAccount();
  await account.refresh();
  assert.equal(account.read().state, "unavailable");
  assert.equal(account.read().daybreak, "unknown");
  assert.doesNotMatch(JSON.stringify(account.read()), /fixture-private-provider-error/);
  assert.equal(getToken(), "workspace-fixture");

  await click("New document");
  await enter("Title", "Заметка");
  await enter("Markdown", markdown, true);
  await click("Save");
  assert.equal(window.location.search, "?company=1&document=42");

  await reload();
  assert.equal(window.location.search, "?company=1&document=42");
  assert.equal(field("Markdown").value, markdown.replaceAll("\r\n", "\n"));
  assert.equal(field("Title").value, "Заметка");

  await enter("Title", "Заметка: новая версия");
  await click("Save");
  assert.equal(saved.markdown, markdown, "editing only the title must not normalize line endings");
  assert.equal(saved.revision, 2);

  nextSaveErrors.push(Response.json({ error: "Document storage unavailable" }, { status: 503 }));
  await enter("Markdown", edited);
  await click("Save");
  assert.match(document.querySelector("[role=alert]").textContent, /unavailable|could not/i);
  assert.equal(field("Markdown").value, edited);
  assert.equal(saved.markdown, markdown);

  const download = [];
  t.mock.method(URL, "createObjectURL", (blob) => {
    download.push(blob);
    return "blob:https://app.test/document";
  });
  t.mock.method(window.HTMLAnchorElement.prototype, "click", function downloadAnchor() {
    download.push(this.download);
  });
  await click("Download Markdown");
  assert.equal(download[1], "document-42.md");
  assert.equal(await download[0].text(), markdown, "download ignores unsaved editor text");
  assert.equal(field("Markdown").value, edited);
  assert.equal(saved.revision, 2, "reading and downloading must not update the document");

  await click("Save");
  assert.equal(saved.revision, 3);
  assert.equal(saved.markdown, edited);
  assert.equal(window.location.search, "?company=1&document=42");

  await click("Back to program");
  await click("Заметка: новая версия");
  assert.equal(field("Markdown").value, edited);
  assert.equal(getToken(), "workspace-fixture");
  assert.equal(statusReads, 1, "the only Codex request was the failed status read");
  assert.deepEqual(writes, ["POST", "PUT", "PUT", "PUT"], "each save should send exactly one request");
  assert.equal(document.querySelector("img, a"), null, "HTML and links are inert in the editor");
  await open("/function/programs?company=2&document=42");
  assert.match(document.querySelector("[role=alert]").textContent, /not found/i);
  assert.equal(document.querySelector("textarea"), null);
  assert.doesNotMatch(document.body.textContent, /Заметка|Вторая ссылка|Download Markdown/);
});

test("partial edits and paste preserve untouched Markdown line endings", async (t) => {
  const saved = {
    id: 42,
    company_id: 1,
    title: "Заметка",
    markdown: "one\r\n\r[other](https://example.invalid/a)\r\n",
    revision: 1,
  };
  const { click, open, enter, field } = await setup(t, async (path, init) => {
    if (path === collection) return Response.json([]);
    assert.equal(path, `${collection}/42`);
    if (init.method === "PUT") {
      const body = JSON.parse(init.body);
      saved.markdown = body.markdown;
      saved.revision++;
    }
    return Response.json(saved);
  });

  await open(`${route}&document=42`);
  const original = saved.markdown;
  const displayed = field("Markdown").value;
  await enter("Markdown", "temporary replacement");
  await enter("Markdown", displayed, false, undefined, "historyUndo");
  await click("Save");
  assert.equal(saved.markdown, original, "undoing a replacement must recover the saved line endings");

  await enter("Markdown", "ONE", false, [0, 3]);
  await click("Save");
  assert.equal(saved.markdown, "ONE\r\n\r[other](https://example.invalid/a)\r\n");

  await enter("Markdown", "строка\r\nещё\n", true, [5, 5]);
  await click("Save");
  assert.equal(saved.markdown, "ONE\r\n\rстрока\r\nещё\n[other](https://example.invalid/a)\r\n");

  await enter("Markdown", "A different body\n", false);
  await click("Save");
  assert.equal(saved.markdown, "A different body\n");

  await enter("Markdown", "A different body\r\n", true);
  await click("Save");
  assert.equal(field("Markdown").value, "A different body\n");
  assert.equal(saved.markdown, "A different body\r\n");
});

test("a delayed save in one program never moves the operator out of another program", async (t) => {
  const write = Promise.withResolvers();
  let signal;
  const { window, document, click, open, enter } = await setup(t, async (path, init) => {
    if (path === collection && init.method === "POST") {
      signal = init.signal;
      return write.promise;
    }
    if (path === collection) return Response.json([]);
    assert.equal(path, "/api/programs/2/documents");
    return Response.json([{ id: 21, company_id: 2, title: "Заметка программы B", revision: 1 }]);
  });

  await click("New document");
  await enter("Title", "Заметка программы A");
  await enter("Markdown", "Первая программа");
  await click("Save");
  await open("/function/programs?company=2");
  assert.equal(signal.aborted, true);
  await act(() => {
    write.resolve(
      Response.json(
        { id: 42, company_id: 1, title: "Заметка программы A", markdown: "Первая программа", revision: 1 },
        { status: 201 },
      ),
    );
  });
  assert.equal(window.location.search, "?company=2");
  assert.match(document.body.textContent, /Заметка программы B/);
  assert.doesNotMatch(document.body.textContent, /Заметка программы A|Первая программа/);
});

test("an earlier 401 cannot end the session before a batched A → B → A commits", async (t) => {
  const pending = Promise.withResolvers();
  const session = getToken();
  setToken("active-session");
  t.after(() => setToken(session));
  let first;
  const { document } = await setup(t, async (_path, init) => {
    if (first) return Response.json([{ id: 17, company_id: 1, title: "Заметки A", revision: 1 }]);
    first = init.signal;
    return pending.promise;
  });
  await act(async () => {
    selectDocument(2, 29);
    selectDocument(1, null);
    assert.ok(first.aborted, "cancel the previous request immediately, not in React cleanup");
    pending.resolve(Response.json({}, { status: 401 }));
    await new Promise(setImmediate);
    assert.equal(getToken(), "active-session");
  });
  assert.equal(getToken(), "active-session");
  assert.match(document.body.textContent, /Заметки A/);
});

test("a download from an earlier visit is dropped even if React batches A → B → A", async (t) => {
  const pending = Promise.withResolvers();
  const original = { id: 17, company_id: 1, title: "Заметки A", markdown: "Текст A", revision: 1 };
  let saved = original;
  const { window, open, click, field } = await setup(t, async (path) => {
    if (path === collection) return Response.json([]);
    if (path.endsWith("/download")) return pending.promise;
    if (path === `${collection}/17`) return Response.json(saved);
    return Response.json({ id: 29, company_id: 2, title: "Заметки B", markdown: "Текст B", revision: 1 });
  });
  const download = t.mock.method(window.HTMLAnchorElement.prototype, "click", () => undefined);
  await open(`${route}&document=17`);
  await click("Download Markdown");
  saved = { ...original, markdown: "Новая редакция A", revision: 2 };
  await act(() => {
    selectDocument(2, 29);
    selectDocument(1, 17);
  });
  await act(() => pending.resolve(new Response(original.markdown, { headers: { "Content-Type": "text/markdown" } })));
  assert.equal(download.mock.callCount(), 0);
  assert.equal(field("Markdown").value, saved.markdown);
});

for (const status of [200, 503]) {
  test(`late save (${status}) leaves B's edits and messages alone; Back reloads A`, async (t) => {
    const a = { id: 17, company_id: 1, title: "Заметки A", markdown: "Текст A", revision: 1 };
    const b = { id: 29, company_id: 2, title: "Заметки B", markdown: "Текст B", revision: 1 };
    const pathA = `${collection}/17`;
    const pathB = "/api/programs/2/documents/29";
    const pending = Promise.withResolvers();
    const writes = [];
    const { window, document, open, click, field, enter } = await setup(t, async (path, init) => {
      if (path === collection) return Response.json([]);
      const doc = path === pathA ? a : b;
      if (init.method !== "PUT") return Response.json(doc);
      const input = JSON.parse(init.body);
      writes.push({ path, ...input });
      if (path === pathA) return pending.promise;
      return Response.json({ ...doc, markdown: input.markdown, revision: 2 });
    });
    await open(`${route}&document=17`);
    await enter("Markdown", "Правка A");
    await click("Save");
    await open("/function/programs?company=2&document=29");
    assert.equal(field("Title").value, b.title);
    assert.equal(field("Markdown").value, b.markdown);
    await enter("Markdown", "Правка B");
    if (status === 200) Object.assign(a, { markdown: "Правка A", revision: 2 });
    await act(() => pending.resolve(Response.json(status === 200 ? a : { error: "Unavailable" }, { status })));
    assert.equal(field("Markdown").value, "Правка B");
    assert.equal(document.querySelector("[role=alert], [role=status]"), null);
    await click("Save");
    assert.deepEqual(writes, [
      { path: pathA, title: a.title, markdown: "Правка A", expected_revision: 1 },
      { path: pathB, title: b.title, markdown: "Правка B", expected_revision: 1 },
    ]);
    assert.equal(document.querySelector("[role=status]").textContent, "Document saved.");
    await act(async () => {
      const back = new Promise((resolve) => window.addEventListener("popstate", resolve, { once: true }));
      window.history.back();
      await back;
    });
    assert.equal(window.location.search, "?company=1&document=17");
    assert.equal(field("Title").value, a.title);
    assert.equal(field("Markdown").value, a.markdown);
    assert.equal(document.querySelector("[role=alert], [role=status]"), null);
  });
}
