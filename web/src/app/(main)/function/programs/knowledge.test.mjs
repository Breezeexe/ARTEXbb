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
    for (const label of [first.title, second.title, "New note"]) {
      const button = page.button(label);
      assert.ok(button?.disabled, `navigation is disabled: ${label}`);
      await act(() => button.click());
      assert.equal(page.field("Content").value, content);
    }
    await page.click("Cancel");
    for (const label of [first.title, second.title, "New note"]) {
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
