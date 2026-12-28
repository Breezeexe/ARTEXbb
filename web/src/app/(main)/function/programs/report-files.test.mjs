import { getToken, setToken } from "@/lib/auth";

import { A, B, browser, fixture, programs } from "./company-harness.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const collection = "/api/companies/1/reports";
const detail = `${collection}/12`;
const attachments = `${detail}/attachments`;
const metadata = { id: 12, company_id: A.id, status: "ready", revision: 1 };

function control(page, label) {
  return page.find(
    (node) =>
      typeof node.props.onClick === "function" && (node.props.children === label || node.props["aria-label"] === label),
  );
}

function click(env, page, label) {
  const button = control(page, label);
  assert.ok(button && !button.props.disabled, `expected enabled control: ${label}`);
  button.props.onClick();
  env.render();
}

function editor(page) {
  const field = page.find((node) => node.props.name === "markdown");
  assert.ok(field, "report editor is visible");
  return field.props;
}

async function openReport(t, markdown, rows = [metadata]) {
  const env = fixture(t, { defer: ({ path }) => path.includes("/reports") || path.endsWith("/policy-versions") });
  env.visit(`${programs}?company=1`);
  const page = env.programsPage({ renderPolicies: true });
  await env.reply(env.lastRequest(), [A, B]);
  await env.reply(env.lastRequest("/api/companies/1/policy-versions"), []);
  click(env, page, "Program reports");
  await env.reply(env.lastRequest(collection), rows);
  click(env, page, "Open report #12");
  await env.reply(env.lastRequest(detail), { ...metadata, markdown });
  return { env, page };
}

function interceptDownloads(t) {
  const downloaded = [];
  let blob;
  const body = { append: () => undefined };
  const createElement = (tag) => {
    assert.equal(tag, "a");
    return {
      click() {
        downloaded.push({ blob, filename: this.download });
      },
      remove: () => undefined,
    };
  };
  Object.assign(document, { body, createElement });
  t.after(() => {
    Reflect.deleteProperty(document, "body");
    Reflect.deleteProperty(document, "createElement");
  });
  t.mock.method(URL, "createObjectURL", (value) => {
    blob = value;
    return "blob:test";
  });
  return downloaded;
}

function interceptClipboard(t, writeText) {
  const clipboard = [];
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: { writeText: writeText ?? (async (value) => clipboard.push(value)) },
  });
  t.after(() => Reflect.deleteProperty(navigator, "clipboard"));
  return clipboard;
}

test("a stale attachment request cannot close the next report's session before unmount", async (t) => {
  const env = fixture(t, { defer: ({ path }) => path.includes("/reports") });
  env.visit(`${programs}?company=1&report=12`);
  env.programsPage({ renderPolicies: true });
  await env.reply(env.lastRequest(), [A, B]);
  await env.reply(env.lastRequest(detail), { ...metadata, markdown: "First report" });
  const session = getToken();
  const pending = env.lastRequest(attachments);
  browser.location.search = "?company=1&report=13";
  await env.reply(pending, {}, 401);
  assert.equal(getToken(), session);
});

test("returning to a report before render cancels its earlier attachment request", async (t) => {
  const env = fixture(t, { defer: ({ path }) => path.includes("/reports") });
  env.visit(`${programs}?company=1&report=12`);
  const page = env.programsPage({ renderPolicies: true });
  await env.reply(env.lastRequest(), [A, B]);
  await env.reply(env.lastRequest(detail), { ...metadata, markdown: "Earlier visit" });
  const pending = env.lastRequest(attachments);

  for (const id of [13, 12]) {
    browser.location.search = `?company=1&report=${id}`;
    browser.dispatchEvent(new Event("popstate"));
  }
  assert.equal(pending.signal.aborted, true, "navigation cancels the outstanding request before render");
  setToken("renewed-session");
  env.render();
  await env.reply(env.lastRequest(detail), { ...metadata, markdown: "New visit" });
  await env.reply(env.lastRequest(attachments), [
    { id: 41, company_id: A.id, report_id: 12, filename: "current.txt", size: 7 },
  ]);
  await env.reply(pending, {}, 401);

  assert.equal(getToken(), "renewed-session");
  assert.ok(control(page, "Download current.txt"));
});

async function replyWithFile(env, path, input, contentType, headers = {}) {
  const call = env.lastRequest(path);
  call.replied = true;
  call.resolve(new Response(input, { headers: { "Content-Type": contentType, ...headers } }));
  await env.flush();
}

test("copy and download use saved Markdown rather than unsaved editor text", async (t) => {
  const markdown = "# Сохранённый текст\r\n\r[Ссылка](https://example.invalid/)  \n";
  const { env, page } = await openReport(t, markdown);
  await env.reply(env.lastRequest(attachments), []);
  const clipboard = interceptClipboard(t);
  const downloaded = interceptDownloads(t);
  const unsaved = "# Несохранённые изменения";
  editor(page).onChange({ currentTarget: { value: unsaved } });
  env.render();
  const cursor = env.calls.length;

  click(env, page, "Copy Markdown");
  await env.flush();
  assert.deepEqual(clipboard, []);
  await replyWithFile(env, `${detail}/download`, markdown, "text/markdown; charset=utf-8", {
    "X-Report-Revision": "1",
  });
  assert.deepEqual(clipboard, [markdown]);
  click(env, page, "Download Markdown");
  await replyWithFile(env, `${detail}/download`, markdown, "text/markdown; charset=utf-8", {
    "X-Report-Revision": "1",
  });
  assert.deepEqual(
    downloaded.map(({ filename }) => filename),
    ["report-12.md"],
  );
  assert.deepEqual(Buffer.from(await downloaded[0].blob.arrayBuffer()), Buffer.from(markdown));
  assert.equal(editor(page).value, unsaved);
  assert.ok(page.find((node) => node.props.role === "status" && node.props.children === "Unsaved changes"));
  assert.ok(env.calls.slice(cursor).every(({ path, method }) => method === "GET" && path.startsWith("/api/")));
  editor(page).onChange({ currentTarget: { value: markdown } });
  env.render();
  assert.ok(page.find((node) => node.props.role === "status" && node.props.children === "Ready"));
});

test("a newer saved revision cannot be copied or downloaded from an older open report", async (t) => {
  const { env, page } = await openReport(t, "Opened report");
  await env.reply(env.lastRequest(attachments), []);
  const downloaded = interceptDownloads(t);
  const clipboard = interceptClipboard(t);
  editor(page).onChange({ currentTarget: { value: "Unsaved editor text" } });
  env.render();

  for (const label of ["Download Markdown", "Copy Markdown"]) {
    for (const headers of [{ "X-Report-Revision": "2" }, {}]) {
      click(env, page, label);
      await env.flush();
      assert.deepEqual(clipboard, []);
      await replyWithFile(env, `${detail}/download`, "Saved from another tab", "text/markdown; charset=utf-8", headers);

      assert.deepEqual(downloaded, []);
      assert.deepEqual(clipboard, []);
      assert.ok(
        page.find(
          (node) =>
            node.props.role === "alert" &&
            node.props.children === "The report changed. Copy any unsaved edits and reopen the report.",
        ),
      );
      assert.equal(editor(page).value, "Unsaved editor text");
      assert.ok(page.find((node) => node.props.role === "status" && node.props.children === "Unsaved changes"));
    }
  }
  editor(page).onChange({ currentTarget: { value: "Opened report" } });
  env.render();
  assert.ok(page.find((node) => node.props.role === "status" && node.props.children === "Ready"));
});

test("copy reports clipboard rejection and does not write when the report becomes inaccessible", async (t) => {
  const { env, page } = await openReport(t, "Opened report");
  await env.reply(env.lastRequest(attachments), []);
  const writes = [];
  interceptClipboard(t, async (value) => {
    writes.push(value);
    throw new DOMException("Permission denied", "NotAllowedError");
  });
  click(env, page, "Copy Markdown");
  await replyWithFile(env, `${detail}/download`, "Opened report", "text/markdown; charset=utf-8", {
    "X-Report-Revision": "1",
  });
  assert.ok(
    page.find(
      (node) => node.props.role === "alert" && node.props.children === "Could not copy Markdown to the clipboard.",
    ),
  );
  assert.deepEqual(writes, ["Opened report"]);

  writes.length = 0;
  click(env, page, "Copy Markdown");
  await env.reply(env.lastRequest(`${detail}/download`), {}, 403);
  assert.deepEqual(writes, []);
  assert.ok(page.find((node) => node.props.role === "alert" && node.props.children === "Denied"));
});

test("failed upload leaves no entry, and two files reopen and download separately", async (t) => {
  const { env, page } = await openReport(t, "# Сохранённый отчёт");
  await env.reply(env.lastRequest(attachments), []);
  const originals = [
    { id: 41, name: "скриншот.png", bytes: new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0, 0xff]), type: "image/png" },
    { id: 42, name: "notes.txt", bytes: new TextEncoder().encode("Текст\r\n "), type: "text/plain" },
  ];
  const entries = originals.map(({ id, name, bytes }) => ({
    id,
    company_id: metadata.company_id,
    report_id: metadata.id,
    filename: name,
    size: bytes.byteLength,
  }));

  async function upload(original, reply, status) {
    const input = page.find((node) => node.props.type === "file");
    assert.ok(input && !input.props.disabled, "attachment picker is enabled");
    const file = new File([original.bytes], original.name, { type: original.type });
    input.props.onChange({ currentTarget: { files: [file], value: original.name } });
    env.render();
    const call = env.lastRequest(attachments);
    assert.equal(call.method, "POST");
    assert.ok(call.body instanceof FormData);
    assert.deepEqual([...call.body.keys()], ["file"]);
    const selected = call.body.get("file");
    assert.equal(selected.name, original.name);
    assert.deepEqual(new Uint8Array(await selected.arrayBuffer()), original.bytes);
    await env.reply(call, reply, status);
  }

  await upload(originals[0], { error: "storage failure" }, 503);
  assert.ok(page.find((node) => node.props.role === "alert"));
  assert.equal(control(page, "Download скриншот.png"), undefined);

  for (const [index, original] of originals.entries()) {
    await upload(original, entries[index], 201);
    assert.ok(control(page, `Download ${original.name}`));
  }
  click(env, page, "Open report #12");
  await env.reply(env.lastRequest(detail), { ...metadata, markdown: "# Сохранённый отчёт" });
  await env.reply(env.lastRequest(attachments), entries);

  const downloaded = interceptDownloads(t);
  for (const original of originals) {
    click(env, page, `Download ${original.name}`);
    await replyWithFile(env, `${attachments}/${original.id}`, original.bytes, "application/octet-stream");
  }
  assert.deepEqual(
    downloaded.map(({ filename }) => filename),
    originals.map(({ name }) => name),
  );
  for (const [index, original] of originals.entries()) {
    assert.deepEqual(new Uint8Array(await downloaded[index].blob.arrayBuffer()), original.bytes);
  }
  assert.equal(editor(page).value, "# Сохранённый отчёт");
  assert.ok(page.find((node) => node.props.role === "status" && node.props.children === "Ready"));
  for (const { method, path } of env.calls) {
    assert.ok(path.startsWith("/api/"));
    if (method !== "GET") assert.deepEqual([method, path], ["POST", attachments]);
  }
});

test("late downloads and attachments from another report are not revealed", async (t) => {
  const other = { ...metadata, id: 13 };
  const path = `${collection}/${other.id}`;
  const { env, page } = await openReport(t, "First report", [metadata, other]);
  const firstFile = { id: 51, company_id: metadata.company_id, report_id: metadata.id, filename: "first.txt", size: 3 };
  await env.reply(env.lastRequest(attachments), [firstFile]);

  const downloaded = interceptDownloads(t);
  click(env, page, "Download first.txt");
  const pending = env.lastRequest(`${attachments}/51`);
  click(env, page, "Open report #13");
  await env.reply(env.lastRequest(path), { ...other, markdown: "Second report" });
  assert.equal(pending.signal.aborted, true);
  await replyWithFile(env, pending.path, "old", "application/octet-stream");
  assert.deepEqual(downloaded, []);
  assert.equal(control(page, "Download first.txt"), undefined);

  const otherAttachments = `${path}/attachments`;
  await env.reply(env.lastRequest(otherAttachments), [firstFile]);
  assert.ok(page.find((node) => node.props.role === "alert"));
  assert.equal(control(page, "Download first.txt"), undefined);

  click(env, page, "Reload attachments");
  await env.reply(env.lastRequest(otherAttachments), [{ ...firstFile, company_id: B.id, report_id: other.id }]);
  assert.ok(page.find((node) => node.props.role === "alert"));
  assert.equal(control(page, "Download first.txt"), undefined);
  assert.equal(editor(page).value, "Second report");
});
