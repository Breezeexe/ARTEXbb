import { act, createElement } from "react";

import { JSDOM } from "jsdom";

import { clearSession, setToken } from "@/lib/auth";

import KnowledgePage from "../knowledge/page.tsx";
import assert from "node:assert/strict";
import { test } from "node:test";

const collection = "/api/knowledge";

async function setup(t, respond) {
  const { window } = new JSDOM("<div id='root'></div>", { url: "http://localhost/function/knowledge/" });
  const { document } = window;
  const globals = { window, document, Event: window.Event, IS_REACT_ACT_ENVIRONMENT: true, fetch: respond };
  const originals = Object.keys(globals).map((name) => [name, Object.getOwnPropertyDescriptor(globalThis, name)]);
  for (const [name, value] of Object.entries(globals)) {
    Object.defineProperty(globalThis, name, { value, writable: true, configurable: true });
  }
  setToken("workspace-session");
  const { createRoot } = await import("react-dom/client");
  const container = document.getElementById("root");
  let root = createRoot(container);
  async function render() {
    await act(() => root.render(createElement(KnowledgePage)));
  }
  t.after(async () => {
    await act(() => root.unmount());
    clearSession();
    window.close();
    for (const [name, original] of originals) {
      if (original) Object.defineProperty(globalThis, name, original);
      else Reflect.deleteProperty(globalThis, name);
    }
  });
  await render();

  const button = (label) =>
    Array.from(document.querySelectorAll("button")).find((item) => item.textContent.trim() === label);
  const field = (label) => {
    const control =
      Array.from(document.querySelectorAll("label")).find((item) => item.textContent === label)?.control ??
      Array.from(document.querySelectorAll("[aria-label]")).find((item) => item.getAttribute("aria-label") === label);
    assert.ok(control, `field: ${label}`);
    return control;
  };
  return {
    document,
    window,
    field,
    button,
    async enter(label, value) {
      const control = field(label);
      assert.ok(control instanceof window.HTMLInputElement || control instanceof window.HTMLTextAreaElement);
      await act(() => {
        Object.getOwnPropertyDescriptor(Object.getPrototypeOf(control), "value").set.call(control, value);
        control.dispatchEvent(new window.InputEvent("input", { bubbles: true }));
      });
    },
    async select(label, value) {
      const control = field(label);
      await act(() => {
        control.value = value;
        control.dispatchEvent(new window.Event("change", { bubbles: true }));
      });
    },
    async click(label) {
      const control = button(label);
      assert.ok(control && !control.disabled, `enabled button: ${label}`);
      await act(() => control.click());
    },
    async reopen() {
      await act(() => root.unmount());
      root = createRoot(container);
      await render();
    },
  };
}

test("a shared note reopens with only the saved Markdown and links; viewing it makes no content request", async (t) => {
  const target = "https://example.invalid/справочник?lang=ru";
  const first = {
    title: "Заметка",
    tags: ["Справка", "Чтение"],
    content: "# Русский текст\n\n![Снимок](/api/unrequested-image)\n\n",
    links: [{ url: target, description: "Адрес в оригинале" }],
  };
  const updated = {
    ...first,
    title: "Новая заметка",
    content: "  **Сохранённая правка**\n\n",
  };
  const path = `${collection}/41`;
  let current = null;
  let version = "2026-03-20T14:15:16.123456Z";
  const requests = [];
  const page = await setup(t, async (url, init) => {
    const method = init.method ?? "GET";
    requests.push([method, url]);
    if (method === "GET" && url === collection) {
      return Response.json({
        notes: current ? [{ id: 41, title: current.title, tags: current.tags }] : [],
        tags: current?.tags ?? [],
      });
    }
    if (method === "POST" && url === collection) {
      current = JSON.parse(init.body);
      assert.deepEqual(current, first);
      return Response.json({ ...current, id: 41, updated_at: version }, { status: 201 });
    }
    if (method === "PUT" && url === path) {
      const body = JSON.parse(init.body);
      assert.equal(body.expected_updated_at, version);
      const { expected_updated_at: _expected, ...next } = body;
      assert.deepEqual(next, updated);
      current = next;
      version = "2026-03-20T14:15:17.123456Z";
      return Response.json({ ...current, id: 41, updated_at: version });
    }
    if (method === "GET" && url === path && current) {
      return Response.json({ ...current, id: 41, updated_at: version });
    }
    if (method === "DELETE" && url === path && current) {
      assert.deepEqual(JSON.parse(init.body), { expected_updated_at: version });
      current = null;
      return new Response(null, { status: 204 });
    }
    throw new Error(`unrequested transport: ${method} ${url}`);
  });

  await page.click("New note");
  await page.enter("Title", first.title);
  await page.enter("Tags", "Справка, Чтение");
  await page.enter("Content", first.content);
  await page.click("Add link");
  await page.enter("Link URL 1", target);
  await page.enter("Link description 1", first.links[0].description);
  await page.click("Save");
  assert.ok(page.button("Edit note"));
  const link = page.document.querySelector(`a[href^="https://example.invalid/"]`);
  assert.equal(link.href, new URL(target).href);
  assert.match(page.document.body.textContent, /Адрес в оригинале/);
  assert.equal(page.document.querySelector("img, iframe, link[rel=prefetch]"), null);

  await page.click("Edit note");
  await page.enter("Title", updated.title);
  await page.enter("Content", updated.content);
  await page.click("Save");
  await page.reopen();
  await page.click(updated.title);
  assert.equal(page.document.querySelector("strong").textContent, "Сохранённая правка");
  assert.doesNotMatch(page.document.body.textContent, /Русский текст/);
  await page.click("Edit note");
  assert.equal(page.field("Content").value, updated.content);
  await page.enter("Content", "Несохранённый текст");
  await page.click("Cancel");
  assert.doesNotMatch(page.document.body.textContent, /Несохранённый текст/);

  page.window.confirm = () => false;
  await page.click("Delete note");
  assert.ok(page.button(updated.title));
  assert.equal(
    requests.some(([method]) => method === "DELETE"),
    false,
  );
  page.window.confirm = () => true;
  await page.click("Delete note");
  await page.reopen();
  assert.equal(page.button(updated.title), undefined);
  assert.equal(requests.filter(([method]) => method === "DELETE").length, 1);
  assert.ok(requests.every(([, url]) => url === collection || url === path));
});

test("search and tag filtering intersect without presenting a late unfiltered response", async (t) => {
  const original = { id: 1, title: "Общая справка", tags: ["Справка"] };
  const another = { id: 2, title: "Другая запись", tags: ["Материалы"] };
  const tags = ["Справка", "Материалы"];
  const searchOnly = Promise.withResolvers();
  let signal;
  const page = await setup(t, async (path, init) => {
    const url = new URL(path, "http://localhost");
    assert.equal(url.pathname, collection);
    const q = url.searchParams.get("q");
    const tag = url.searchParams.get("tag");
    if (q && !tag) {
      assert.equal(q, "справка");
      signal = init.signal;
      return searchOnly.promise;
    }
    if (q && tag) {
      assert.equal(q, "справка");
      assert.equal(tag, "Справка");
      return Response.json({ notes: [original], tags });
    }
    return Response.json({ notes: [original, another], tags });
  });
  assert.ok(page.button(another.title));
  await page.enter("Search notes", "справка");
  await page.select("Filter by tag", "Справка");
  assert.ok(page.button(original.title));
  assert.equal(page.button(another.title), undefined);
  assert.equal(signal.aborted, true);
  await act(() => searchOnly.resolve(Response.json({ notes: [original, another], tags })));
  assert.equal(page.button(another.title), undefined);
  assert.equal(page.field("Filter by tag").options.length, 3);
});

test("a conflicting save keeps the draft until the operator explicitly reopens the note", async (t) => {
  const title = "Заметка о правках";
  const summary = { id: 8, title, tags: [] };
  const path = `${collection}/8`;
  const version = "2026-03-20T14:15:16.123456Z";
  const initial = { ...summary, links: [], content: "Исходный текст", updated_at: version };
  const latest = { ...initial, content: "Обновление в другой вкладке", updated_at: "2026-03-20T14:15:17.123456Z" };
  let saved = initial;
  const page = await setup(t, async (url, init) => {
    if (url === collection && init.method === "GET") return Response.json({ notes: [summary], tags: [] });
    if (url === path && init.method === "GET") return Response.json(saved);
    assert.equal(url, path);
    assert.equal(init.method, "PUT");
    assert.equal(JSON.parse(init.body).expected_updated_at, version);
    saved = latest;
    return Response.json({ error: "Note has changed" }, { status: 409 });
  });
  await page.click(title);
  await page.click("Edit note");
  await page.enter("Content", "Моя несохранённая правка");
  await page.click("Save");
  assert.equal(page.field("Content").value, "Моя несохранённая правка");
  assert.ok(page.document.querySelector("[role=alert]"));
  await page.click("Cancel");
  await page.click("Close note");
  await page.click(title);
  assert.match(page.document.body.textContent, /Обновление в другой вкладке/);
  assert.doesNotMatch(page.document.body.textContent, /Моя несохранённая правка/);
});

test("list navigation cannot discard a new note or an edited note before Cancel", async (t) => {
  const first = { id: 8, title: "Первая запись", tags: [] };
  const second = { id: 9, title: "Вторая запись", tags: [] };
  const page = await setup(t, async (url) => {
    if (url === collection) return Response.json({ notes: [first, second], tags: [] });
    assert.equal(url, `${collection}/${first.id}`);
    return Response.json({ ...first, content: "Принятый текст", links: [], updated_at: "2026-03-20T14:15:16.123456Z" });
  });

  async function checkDraft(content) {
    await page.enter("Content", content);
    for (const label of [first.title, second.title, "New note", "AI proposals"]) {
      const button = page.button(label);
      assert.ok(button?.disabled, `navigation is disabled: ${label}`);
      await act(() => button.click());
      assert.equal(page.field("Content").value, content);
    }
    await page.click("Cancel");
    for (const label of [first.title, second.title, "New note", "AI proposals"]) {
      assert.equal(page.button(label)?.disabled, false);
    }
  }

  await page.click("New note");
  await checkDraft("Новая заметка");
  await page.click(first.title);
  await page.click("Edit note");
  await checkDraft("Несохранённая правка");
  assert.match(page.document.body.textContent, /Принятый текст/);
});

test("export downloads all accepted notes as JSON regardless of the active filter", async (t) => {
  const snapshot = {
    version: 1,
    notes: [
      {
        title: "Справочник",
        tags: ["Reference"],
        content: "# Заметки\n\nТекст  \n",
        links: [{ url: "https://example.invalid/reference", description: "Источник" }],
      },
      { title: "別のノート", tags: [], content: "", links: [] },
    ],
  };
  const page = await setup(t, async (url, init) => {
    if (url === `${collection}/export` && init.method === "GET") {
      return new Response(JSON.stringify(snapshot), {
        headers: {
          "Content-Type": "application/json",
          "Content-Disposition": 'attachment; filename="knowledge.json"',
        },
      });
    }
    assert.ok(url === collection || url === `${collection}?q=unmatched`, `unexpected request: ${url}`);
    return Response.json({ notes: [], tags: [] });
  });
  const createURL = t.mock.method(URL, "createObjectURL", () => "blob:http://localhost/knowledge");
  const download = t.mock.method(page.window.HTMLAnchorElement.prototype, "click", function () {
    assert.equal(this.download, "knowledge.json");
    assert.equal(this.href, "blob:http://localhost/knowledge");
  });

  await page.enter("Search notes", "unmatched");
  await page.click("Export JSON");

  assert.equal(page.field("Search notes").value, "unmatched");
  assert.equal(download.mock.callCount(), 1);
  const [blob] = createURL.mock.calls[0].arguments;
  assert.equal(blob.type, "application/json");
  assert.deepEqual(JSON.parse(await blob.text()), snapshot);
});

test("export does not download data outside the accepted-note format", async (t) => {
  const page = await setup(t, async (url) => {
    if (url === `${collection}/export`) {
      return Response.json({ version: 1, notes: [], proposals: [{ title: "Not accepted" }] });
    }
    assert.equal(url, collection);
    return Response.json({ notes: [], tags: [] });
  });
  const download = t.mock.method(page.window.HTMLAnchorElement.prototype, "click", () =>
    assert.fail("unexpected download"),
  );
  await page.click("Export JSON");
  assert.equal(download.mock.callCount(), 0);
  assert.equal(page.document.querySelector('[role="alert"]').textContent, "Knowledge export failed.");
});

async function chooseKnowledgeFile(page, file) {
  const input = page.field("Knowledge JSON file");
  assert.equal(input.type, "file");
  await act(() => {
    Object.defineProperty(input, "files", { configurable: true, value: file ? [file] : [] });
    input.dispatchEvent(new page.window.Event("change", { bubbles: true }));
  });
}

test("import sends the selected JSON unchanged, only after confirmation, and refreshes the catalog", async (t) => {
  const note = {
    title: "Импортированная заметка",
    tags: ["参考"],
    content: "  **Содержимое**\r\n\n",
    links: [{ url: "https://example.invalid/reference", description: "Описание" }],
  };
  const snapshot = JSON.stringify({ version: 1, notes: [note] }, null, 2);
  const file = new File([snapshot], "knowledge.json", { type: "application/json" });
  let restored = null;
  const page = await setup(t, async (url, init) => {
    if (url === `${collection}/import` && init.method === "POST") {
      assert.equal(init.headers["Content-Type"], "application/json");
      assert.equal(init.body, file);
      assert.equal(await init.body.text(), snapshot);
      restored = { id: 21, ...note, updated_at: "2026-03-20T14:15:16.123456Z" };
      return Response.json({ imported: 1 });
    }
    if (url === `${collection}/21`) {
      assert.ok(restored);
      return Response.json(restored);
    }
    assert.ok(url === collection || url === `${collection}?q=unmatched`, `unexpected request: ${url}`);
    const notes =
      restored && url === collection ? [{ id: restored.id, title: restored.title, tags: restored.tags }] : [];
    return Response.json({ notes, tags: restored?.tags ?? [] });
  });
  let confirm = false;
  t.mock.method(page.window, "confirm", (message) => {
    assert.match(message, /Existing notes are kept.*same file again creates copies/);
    return confirm;
  });

  await page.enter("Search notes", "unmatched");
  await page.click("Import JSON");
  await chooseKnowledgeFile(page, null);
  await chooseKnowledgeFile(page, file);
  assert.equal(restored, null);
  assert.equal(page.field("Search notes").value, "unmatched");

  confirm = true;
  await page.click("Import JSON");
  await chooseKnowledgeFile(page, file);
  assert.equal(page.field("Search notes").value, "");
  assert.match(page.document.body.textContent, /Imported notes: 1\./);
  await page.click(note.title);
  assert.equal(page.document.querySelector("strong").textContent, "Содержимое");
  assert.equal(page.document.querySelector(`a[href="${note.links[0].url}"]`).textContent, note.links[0].url);
  assert.match(page.document.body.textContent, /Описание/);
});

test("invalid import explains the error without changing the saved note, filter, or draft", async (t) => {
  const saved = { id: 8, title: "Сохранённая заметка", tags: [] };
  const path = `${collection}/8`;
  let reply;
  const importResponse = new Promise((resolve) => {
    reply = resolve;
  });
  const page = await setup(t, async (url, init) => {
    if (url === `${collection}/import` && init.method === "POST") return importResponse;
    if (url === path) {
      return Response.json({ ...saved, content: "Не изменено", links: [], updated_at: "2026-03-20T14:15:16.123456Z" });
    }
    assert.ok(url === collection || url === `${collection}?q=note`, `unexpected request: ${url}`);
    return Response.json({ notes: [saved], tags: [] });
  });
  t.mock.method(page.window, "confirm", () => true);

  await page.enter("Search notes", "note");
  await page.click(saved.title);
  await page.click("Import JSON");
  await chooseKnowledgeFile(page, new File(["{}"], "broken.json"));
  for (const label of ["Import JSON", "Export JSON", "Edit note", "Delete note"]) {
    assert.ok(page.button(label)?.disabled, `disabled while importing: ${label}`);
  }
  await act(() => reply(Response.json({ error: "Private invalid field value", note: 2 }, { status: 400 })));

  assert.equal(
    page.document.querySelector('[role="alert"]').textContent,
    "Note 2: invalid title, tags, content or links.",
  );
  assert.doesNotMatch(page.document.body.textContent, /Private invalid field value/);
  assert.equal(page.field("Search notes").value, "note");
  assert.match(page.document.body.textContent, /Не изменено/);
  assert.equal(page.button(saved.title).getAttribute("aria-pressed"), "true");
  await page.click("Edit note");
  await page.enter("Content", "Черновик");
  assert.ok(page.button("Import JSON")?.disabled);
  assert.ok(page.button("Export JSON")?.disabled);
  assert.equal(page.field("Content").value, "Черновик");
});

test("import reports storage and per-note size failures without showing raw server details", async (t) => {
  let status = 503;
  const page = await setup(t, async (url) => {
    if (url === collection) return Response.json({ notes: [], tags: [] });
    return Response.json({ error: "Private details", note: 2 }, { status });
  });
  t.mock.method(page.window, "confirm", () => true);
  const file = new File(["{}"], "knowledge.json");
  await chooseKnowledgeFile(page, file);
  assert.match(page.document.querySelector('[role="alert"]').textContent, /storage is unavailable/i);
  status = 413;
  await chooseKnowledgeFile(page, file);
  assert.match(page.document.querySelector('[role="alert"]').textContent, /Note 2.*2 MiB/);
  assert.doesNotMatch(page.document.body.textContent, /Private details/);
});

test("proposals for new notes can be rejected or accepted without joining the catalog first", async (t) => {
  const proposalsPath = `${collection}/proposals`;
  const target = "https://example.invalid/reference";
  const accepted = {
    title: "Новая справка",
    tags: ["Справка"],
    content: `![Не загружать](${target})\n# Предложенный Markdown`,
    links: [{ url: target, description: "Предложенная ссылка" }],
  };
  const rejected = { ...accepted, title: "Не добавлять" };
  const pending = new Map([
    [13, accepted],
    [14, rejected],
  ]);
  let saved;
  const version = "2026-03-20T14:15:16.123456Z";
  const page = await setup(t, async (path, { method, body }) => {
    if (method === "GET" && path === collection) {
      return Response.json({
        notes: saved ? [{ id: 21, title: saved.title, tags: saved.tags }] : [],
        tags: saved?.tags ?? [],
      });
    }
    if (method === "GET" && path === `${collection}/21`) return Response.json(saved);
    if (method === "GET" && path === proposalsPath) {
      return Response.json(Array.from(pending, ([id, { title }]) => ({ id, note_id: null, title })));
    }
    if (method === "GET" && path.startsWith(`${proposalsPath}/`)) {
      const id = Number(path.split("/").at(-1));
      assert.ok(pending.has(id));
      return Response.json({ id, current: null, proposed: pending.get(id), stale: false });
    }
    if (method === "POST") {
      assert.deepEqual(JSON.parse(body), {});
      if (path === `${proposalsPath}/14/reject`) {
        assert.ok(pending.delete(14));
        return new Response(null, { status: 204 });
      }
      assert.equal(path, `${proposalsPath}/13/accept`);
      assert.ok(pending.delete(13));
      saved = { ...accepted, id: 21, updated_at: version };
      return Response.json(saved);
    }
    assert.fail(`unexpected request: ${method} ${path}`);
  });

  assert.match(page.document.body.textContent, /No notes yet/);
  assert.equal(page.button(accepted.title), undefined);
  assert.equal(page.button(rejected.title), undefined);
  await page.click("AI proposals");
  await page.click(rejected.title);
  await page.click("Reject proposal");
  assert.equal(page.button(rejected.title), undefined);
  await page.reopen();
  assert.match(page.document.body.textContent, /No notes yet/);
  await page.click("AI proposals");
  assert.equal(page.button(rejected.title), undefined);
  await page.click(accepted.title);
  assert.match(page.document.body.textContent, /Предложенный Markdown/);
  assert.match(page.document.body.textContent, /Справка/);
  assert.match(page.document.body.textContent, /Предложенная ссылка/);
  assert.match(page.document.body.textContent, /https:\/\/example\.invalid\/reference/);
  assert.equal(page.document.querySelector(`a[href="${target}"], img, iframe, link[rel=prefetch]`), null);
  await page.click("Accept proposal");
  assert.ok(page.button("Edit note"), "the accepted note opens immediately");

  await page.reopen();
  assert.equal(page.button(rejected.title), undefined);
  await page.click(accepted.title);
  assert.ok(page.document.querySelector(`a[href="${target}"]`));
  await page.click("AI proposals");
  assert.match(page.document.body.textContent, /No pending proposals/);
});

test("rejecting an edit preserves the note and a conflicting acceptance requires a fresh comparison", async (t) => {
  const proposalsPath = `${collection}/proposals`;
  const version = "2026-03-20T14:15:16.123456Z";
  const updatedVersion = "2026-03-20T14:15:18.123456Z";
  const initial = {
    id: 21,
    title: "Текущая заметка",
    tags: ["Старый тег"],
    content: "Исходный текст",
    links: [{ url: "https://example.invalid/old", description: "Исходная ссылка" }],
    updated_at: version,
  };
  const accepted = {
    title: "Предложенная правка",
    tags: ["Новый тег"],
    content: "**Новый текст**",
    links: [{ url: "https://example.invalid/new", description: "Новая ссылка" }],
  };
  const rejected = { ...accepted, title: "Отклонённая правка" };
  const proposals = new Map([
    [13, accepted],
    [14, rejected],
  ]);
  let saved = initial;
  const attempts = [];
  const page = await setup(t, async (path, { method, body }) => {
    if (method === "GET" && path === collection) {
      return Response.json({ notes: [{ id: saved.id, title: saved.title, tags: saved.tags }], tags: saved.tags });
    }
    if (method === "GET" && path === `${collection}/21`) return Response.json(saved);
    if (method === "GET" && path === proposalsPath) {
      return Response.json(Array.from(proposals, ([id, { title }]) => ({ id, note_id: saved.id, title })));
    }
    if (method === "GET" && path.startsWith(`${proposalsPath}/`)) {
      const id = Number(path.split("/").at(-1));
      assert.ok(proposals.has(id));
      return Response.json({ id, current: saved, proposed: proposals.get(id), stale: saved.updated_at !== version });
    }
    if (method === "POST" && path === `${proposalsPath}/14/reject`) {
      assert.deepEqual(JSON.parse(body), {});
      assert.ok(proposals.delete(14));
      return new Response(null, { status: 204 });
    }
    if (method === "POST" && path === `${proposalsPath}/13/accept`) {
      const { expected_updated_at: expected } = JSON.parse(body);
      attempts.push(expected);
      if (expected !== saved.updated_at) return Response.json({ error: "Note has changed" }, { status: 409 });
      assert.ok(proposals.delete(13));
      saved = { ...accepted, id: saved.id, updated_at: "2026-03-20T14:15:20.123456Z" };
      return Response.json(saved);
    }
    assert.fail(`unexpected request: ${method} ${path}`);
  });
  const snapshot = (name) => {
    const section = page.document.querySelector(`section[aria-label="${name}"]`);
    assert.ok(section);
    return section.textContent;
  };

  await page.click("AI proposals");
  assert.equal(page.button(accepted.title)?.closest("section")?.getAttribute("aria-label"), "AI proposals");
  await page.click(rejected.title);
  assert.match(
    snapshot("Current note"),
    /Текущая заметка.*Старый тег.*Исходный текст.*Исходная ссылка.*example\.invalid\/old/,
  );
  assert.match(
    snapshot("Proposed note"),
    /Отклонённая правка.*Новый тег.*Новый текст.*Новая ссылка.*example\.invalid\/new/,
  );
  await page.click("Reject proposal");
  await page.reopen();
  await page.click(initial.title);
  assert.match(page.document.body.textContent, /Исходный текст/);
  assert.doesNotMatch(page.document.body.textContent, /Отклонённая правка/);

  await page.click("AI proposals");
  assert.equal(page.button(rejected.title), undefined);
  await page.click(accepted.title);
  saved = { ...initial, content: "Ручная правка в другой вкладке", updated_at: updatedVersion };
  await page.click("Accept proposal");
  assert.match(page.document.querySelector("[role=alert]").textContent, /Reload the comparison/);
  assert.equal(page.button("Accept proposal")?.disabled, true);
  assert.match(snapshot("Current note"), /Исходный текст/);
  assert.deepEqual(attempts, [version]);
  assert.equal(saved.content, "Ручная правка в другой вкладке");

  await page.click("Reload comparison");
  assert.match(snapshot("Current note"), /Ручная правка в другой вкладке/);
  assert.match(snapshot("Proposed note"), /Новый текст/);
  assert.match(page.document.body.textContent, /changed after the proposal was made/);
  assert.deepEqual(attempts, [version], "reloading only compares, it never accepts");
  await page.click("Accept proposal");
  assert.deepEqual(attempts, [version, updatedVersion]);
  assert.equal(page.document.querySelector("strong")?.textContent, "Новый текст");

  await page.reopen();
  assert.equal(page.button(initial.title), undefined);
  await page.click(accepted.title);
  assert.equal(page.document.querySelector("strong")?.textContent, "Новый текст");
  await page.click("AI proposals");
  assert.match(page.document.body.textContent, /No pending proposals/);
});
