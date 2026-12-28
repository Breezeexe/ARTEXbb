import {
  A,
  assertStored,
  B,
  browser,
  directoryPath,
  fixture,
  localStorage,
  panel,
  picker,
  programs,
  useCompanyStore,
} from "./company-harness.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const route = `${programs}?company=1&policy=7&x=3&x=4#keep`;
const tasks = "/function/tasks";
const tasksA = "/api/tasks?company=1";
const state = () => useCompanyStore.getState();
const directoryReads = (env) => env.calls.filter(({ path }) => path === directoryPath).length;

async function setup(t) {
  const env = fixture(t);
  env.visit(route);
  const page = env.programsPage();
  await env.reply(env.lastRequest(), [A, B]);
  const { directory } = state();
  assertConfirmed(page);
  return { env, page, directory };
}

function assertConfirmed(page) {
  assertStored(A);
  assert.equal(picker(page)?.props.value, A.id);
  assert.equal(panel(page)?.props.companyId, A.id);
  assert.equal(panel(page)?.props.policyId, 7);
  assert.equal(browser.location.pathname + browser.location.search + browser.location.hash, route);
}

function reload(env, page) {
  panel(page).props.reloadDirectory();
  env.render();
  return env.lastRequest();
}

test("same-owner Reload keeps the verified context and panel through repeated successful refreshes", async (t) => {
  const { env, page } = await setup(t);
  const initialReads = directoryReads(env);
  const originalPanel = panel(page);
  for (let attempt = 1; attempt <= 3; attempt++) {
    const before = state().directory;
    const pending = reload(env, page);
    assertConfirmed(page);
    assert.equal(panel(page)?.type, originalPanel.type);
    assert.equal(panel(page)?.key, originalPanel.key);
    assert.equal(state().directory, before);
    await env.reply(pending, [A, B]);
    assertConfirmed(page);
    assert.equal(panel(page)?.type, originalPanel.type);
    assert.equal(panel(page)?.key, originalPanel.key);
    // Each manual reload increments the read count once, not the context lifetime.
    assert.equal(directoryReads(env), initialReads + attempt);
  }
});

for (const [label, body, status] of [
  ["malformed directory", [{ ...B, scope: {} }], 200],
  ["HTTP 503", { error: "directory unavailable" }, 503],
]) {
  test(`same-owner Reload preserves its verified snapshot after ${label}`, async (t) => {
    const { env, page, directory } = await setup(t);
    const pending = reload(env, page);
    assertConfirmed(page);
    await env.reply(pending, body, status);
    assertConfirmed(page);
    assert.equal(state().directory, directory);
  });
}

test("a second Reload aborts only the first Reload without unmounting the owner", async (t) => {
  const { env, page, directory } = await setup(t);
  const old = reload(env, page);
  assertConfirmed(page);
  const replacement = reload(env, page);
  assert.notEqual(old, replacement);
  assert.equal(old.signal.aborted, true);
  assert.equal(replacement.signal.aborted, false);
  assertConfirmed(page);
  await env.reply(old, [B]);
  assertConfirmed(page);
  assert.equal(state().directory, directory);
  await env.reply(replacement, [A, B]);
  assertConfirmed(page);
});

test("a superseded same-owner Reload cannot erase the confirmed context", async (t) => {
  const { env, page } = await setup(t);
  const pending = reload(env, page);
  assertConfirmed(page);
  env.sidebar();
  const newer = env.lastRequest();
  assert.notEqual(newer, pending);
  await env.reply(newer, [A, B]);
  assert.equal(pending.signal.aborted, true);
  assertConfirmed(page);
  await env.reply(pending, [B]);
  assertConfirmed(page);
});

test("leaving for Tasks during Reload keeps A and ignores the abandoned response", async (t) => {
  const { env, page } = await setup(t);
  const pending = reload(env, page);
  page.unmount();
  env.visit(tasks);
  const since = env.calls.length;
  env.tasksPage();
  assert.equal(pending.signal.aborted, true);
  assert.deepEqual(
    env.calls
      .slice(since)
      .filter(({ path }) => path.startsWith("/api/tasks"))
      .map(({ path }) => path),
    [tasksA],
  );
  assertStored(A);
  await env.reply(pending, [B]);
  assertStored(A);
  assert.equal(browser.location.pathname, tasks);
});

test("only a committed deletion from a same-owner Reload clears A and canonicalizes its URL", async (t) => {
  const { env, page } = await setup(t);
  const pending = reload(env, page);
  assertConfirmed(page);
  await env.reply(pending, [B]);
  assertStored(null);
  assert.equal(picker(page)?.props.value, "");
  assert.equal(panel(page), undefined);
  assert.equal(browser.location.pathname + browser.location.search + browser.location.hash, `${programs}?x=3&x=4#keep`);
});

for (const [label, query] of [
  ["different owner", "?company=2"],
  ["invalid owner", "?company=-1"],
  ["unscoped route", ""],
]) {
  test(`${label} still clears A before verification`, async (t) => {
    const { env, page } = await setup(t);
    env.visit(programs + query);
    assertStored(null);
    assert.equal(panel(page), undefined);
  });
}

test("rehydration cannot replace the verified directory or label with persisted service fields", async (t) => {
  const { env, page, directory } = await setup(t);
  localStorage.setItem(
    "artex-active-company",
    JSON.stringify({
      state: {
        companyId: A.id,
        companyName: "Untrusted saved name",
        directory: { revision: 999, rows: [B] },
      },
      version: 0,
    }),
  );
  await useCompanyStore.persist.rehydrate();
  await env.flush();
  assert.equal(state().directory, directory);
  assertConfirmed(page);
  const reads = directoryReads(env);
  await env.flush();
  assert.equal(directoryReads(env), reads);
  assertConfirmed(page);
});

test("Tasks URL arriving before Programs unmount does not clear the confirmed filter", async (t) => {
  const { env, page } = await setup(t);
  const old = reload(env, page);
  env.visit(tasks);
  page.unmount();
  env.tasksPage();
  assert.ok(old.signal.aborted);
  assertStored(A);
  assert.ok(env.calls.some(({ path }) => path === tasksA));
  assert.ok(!env.calls.some(({ path }) => path === "/api/tasks"));
});

test("mounted policy panel reloads metadata and detail after each explicit decision", async (t) => {
  const list = "/api/companies/1/policy-versions";
  const detail = `${list}/7`;
  const env = fixture(t, { defer: (call) => call.path.startsWith(list) });
  env.visit(route);
  const page = env.programsPage();
  await env.reply(env.lastRequest(), [A, B]);
  const original = panel(page);
  const view = env.mount(() => {
    const node = panel(page);
    assert.equal(node.type, original.type);
    assert.equal(node.key, original.key);
    return node.type(node.props);
  });
  const dialog = () => view.find((node) => typeof node.props.onDecide === "function")?.props;
  let metadata = {
    company_id: 1,
    policy_version_id: 7,
    revision: 1,
    version_label: "1.0",
    source_type: "manual",
    status: "draft",
    created_by: "user:1",
    created_at: "2026-01-02T00:00:00Z",
    content_sha256: "a".repeat(64),
    decisions: [],
  };
  async function completeReads() {
    await env.reply(env.lastRequest(list), [metadata]);
    assert.ok(!dialog() || dialog().busy);
    await env.reply(env.lastRequest(detail), {
      ...metadata,
      source_document: "rules",
      normalized_policy: {},
      ambiguities: [],
    });
    assert.equal(dialog().policy.status, metadata.status);
    assert.equal(dialog().busy, false);
    assertConfirmed(page);
  }
  await completeReads();
  for (const [action, status] of [
    ["approve", "approved"],
    ["revoke", "revoked"],
  ]) {
    const decide = dialog().onDecide;
    decide(action, "Reviewed");
    decide(action, "Reviewed");
    env.render();
    const path = `${detail}/${action}`;
    assert.equal(env.calls.filter((call) => call.path === path && call.method === "POST").length, 1);
    const decision = { status, actor_id: 1, reason: "Reviewed", decided_at: "2026-01-03T00:00:00Z" };
    metadata = { ...metadata, status, decisions: [...metadata.decisions, decision] };
    await env.reply(env.lastRequest(path), metadata);
    await env.reply(env.lastRequest(), [A, B]);
    await completeReads();
  }
  assert.equal(env.calls.filter((call) => call.method === "POST").length, 2);
});

test("directory reload cannot change the confirmed filter after the destination URL is published", async (t) => {
  const { env, page } = await setup(t);
  const old = reload(env, page);
  browser.history.pushState(null, "", tasks);
  browser.dispatchEvent(new Event("popstate"));
  await env.reply(old, [B]);
  assertStored(A);
  page.unmount();
  env.tasksPage();
  assert.ok(env.calls.some(({ path }) => path === tasksA));
});
