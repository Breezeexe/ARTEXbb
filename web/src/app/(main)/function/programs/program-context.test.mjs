import { programsHref } from "@/lib/program-route";

import {
  A,
  active,
  assertStored,
  assets,
  B,
  browser,
  directoryPath,
  fixture,
  item,
  panel,
  picker,
  programs,
} from "./company-harness.mjs";
import assert from "node:assert/strict";
import test from "node:test";

async function start(t) {
  const env = fixture(t);
  env.visit(`${programs}?company=1`);
  const page = env.programsPage();
  await env.reply(env.lastRequest(), [A, B]);
  assertStored(A);
  assert.equal(programsHref(active()), `${programs}?company=1`);
  return { env, page };
}

for (const query of [
  "company=no",
  "company=0",
  "company=-1",
  "company=9007199254740992",
  "company=1&company=2",
  "company=1&policy=0",
  "policy=1",
  "company=3",
]) {
  test(`invalid or missing route ${query} clears A before entering Tasks and Assets`, async (t) => {
    const { env, page } = await start(t);
    env.visit(`${programs}?${query}`);
    assertStored(null);
    await env.reply(env.lastRequest(), [A, B]);
    assertStored(null);
    assert.equal(programsHref(active()), programs);
    assert.equal(panel(page), undefined);
    assert.ok(page.find((node) => node.props.message === "Program or policy version not found."));
    page.unmount();
    env.visit("/function/tasks");
    const tasks = env.tasksPage();
    assert.deepEqual(
      env.calls.filter((c) => c.path.startsWith("/api/tasks")).map((c) => c.path),
      ["/api/tasks"],
    );
    tasks.unmount();
    env.visit(`${assets}?tab=ip`);
    env.assetsPage();
    await new Promise((resolve) => setTimeout(resolve, 10));
    assert.deepEqual(
      env.calls.filter((c) => c.path.startsWith("/api/assets?")).map((c) => c.path),
      ["/api/assets?type=ip&limit=50&offset=0"],
    );
  });
}

test("sidebar only changes the route; the page confirms B, then policy navigation reuses B", async (t) => {
  const { env, page } = await start(t);
  const sidebar = env.sidebar();
  await env.reply(env.lastRequest(), [A, B]);
  env.visit(`${programs}?company=1&policy=9&view=compact#keep`);
  item(sidebar, B).props.onSelect();
  env.render();
  assert.equal(browser.location.search + browser.location.hash, "?company=2&view=compact#keep");
  assertStored(null);
  assert.equal(panel(page), undefined);
  await env.reply(env.lastRequest(), [A, B]);
  assertStored(B);
  const count = env.calls.length;
  env.visit(`${programs}?company=2&policy=7`);
  assert.equal(env.calls.length, count);
  assert.equal(panel(page).props.policyId, 7);
  assertStored(B);
});

test("back/forward A → B → A keeps the picker but requires fresh confirmation; late reads cannot publish", async (t) => {
  const { env, page } = await start(t);
  env.visit(`${programs}?company=2`);
  const old = env.lastRequest();
  assertStored(null);
  assert.equal(picker(page).props.value, 2);
  assert.equal(panel(page), undefined);
  env.visit(`${programs}?company=1`);
  assert.ok(old.signal.aborted);
  assertStored(null);
  await env.reply(env.lastRequest(), [A]);
  assertStored(A);
  await env.reply(old, [B]);
  assertStored(A);
  assert.equal(panel(page).props.companyId, A.id);
  env.visit(programs);
  assertStored(null);
  await env.reply(env.lastRequest(), [A]);
  assertStored(null);
});

test("failed switch and abandoned GET cannot reinstate the old program", async (t) => {
  const { env, page } = await start(t);
  env.visit(`${programs}?company=2`);
  await env.reply(env.lastRequest(), {}, 503);
  assertStored(null);
  assert.ok(page.find((node) => typeof node.props.retry === "function"));
  assert.equal(panel(page), undefined);
  env.visit(`${programs}?company=1`);
  const abandoned = env.lastRequest(directoryPath);
  page.unmount();
  assert.ok(abandoned.signal.aborted);
  await env.reply(abandoned, [A]);
  assertStored(null);
});

test("opening a document link waits for its program and never shows the previous program's text", async (t) => {
  const env = fixture(t, { defer: (call) => call.path.includes("/documents") });
  env.visit(`${programs}?company=1&document=23`);
  const page = env.programsPage({ renderPolicies: true });
  const body = () => page.find((node) => node.props.name === "markdown")?.props.defaultValue;
  assert.equal(body(), undefined);
  await env.reply(env.lastRequest(), [A, B]);
  const first = env.lastRequest("/api/programs/1/documents/23");
  env.visit(`${programs}?company=2&document=23`);
  await env.reply(env.lastRequest(), [A, B]);
  await env.reply(env.lastRequest("/api/programs/2/documents/23"), { error: "Document not found" }, 404);
  await env.reply(first, { id: 23, company_id: 1, title: "Заметки", revision: 1, markdown: "Текст A" });
  assertStored(B);
  assert.equal(body(), undefined);
  assert.ok(page.find((node) => node.props.children === "Document not found in this program."));
  env.visit(`${programs}?company=1&document=23`);
  await env.reply(env.lastRequest(), [A, B]);
  await env.reply(env.lastRequest("/api/programs/1/documents/23"), {
    id: 23,
    company_id: 1,
    title: "Заметки",
    revision: 1,
    markdown: "Текст A",
  });
  assert.equal(body(), "Текст A");
});
