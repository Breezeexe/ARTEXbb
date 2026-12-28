import { api } from "@/lib/api";

import {
  A,
  assertStored,
  B,
  browser,
  fixture,
  localStorage,
  openSidebar,
  panel,
  programs,
  useCompanyStore,
} from "./company-harness.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const session = "test-session";
const route = "?company=1&policy=7&x=3&x=4#version";
const unavailable = "Policy access is unavailable. Try again later.";
const forbidden = "Policy access requires the sole active operator and a password session.";
const state = () => useCompanyStore.getState();
const message = (page) => page.find((node) => typeof node.props.retry === "function")?.props.message;

function setup(t, addOlder = false) {
  const env = fixture(t);
  env.visit(programs + route);
  localStorage.setItem("artex_token", session);
  const oldest = addOlder ? manualRead(env) : undefined;
  const page = env.programsPage();
  const original = env.lastRequest();
  const sidebar = env.sidebar();
  openSidebar(env, sidebar);
  const newer = env.lastRequest();
  assert.notEqual(newer, original);
  return { env, page, original, sidebar, newer, oldest };
}

function manualRead(env) {
  const request = state().loadDirectory(api.companies);
  return { ...request, call: env.lastRequest() };
}

function failureRevision(status) {
  assert.equal(state().directoryFailure?.status, status);
  const revision = state().directoryFailure.revision;
  assert.ok(revision > 0);
  return revision;
}

async function closeSidebar(env, sidebar) {
  sidebar.find((node) => node.type === "Popover").props.onOpenChange(false);
  await env.flush();
}

function assertSession() {
  assert.equal(localStorage.getItem("artex_token"), session);
  assert.equal(browser.location.pathname, programs);
  assert.equal(browser.location.search + browser.location.hash, route);
}

for (const [olderStatus, newerStatus, expectedMessage] of [
  [401, 503, unavailable],
  [404, 503, unavailable],
  [503, 403, forbidden],
]) {
  for (const newerFirst of [true, false]) {
    const order = newerFirst ? "newer first" : "older first";
    test(`closing sidebar preserves terminal ${newerStatus} over older ${olderStatus}: ${order}`, async (t) => {
      const { env, page, original, sidebar, newer } = setup(t);

      if (!newerFirst) await env.reply(original, {}, olderStatus);
      await env.reply(newer, {}, newerStatus);
      assert.equal(message(page), expectedMessage);
      const revision = failureRevision(newerStatus);
      await closeSidebar(env, sidebar);
      assert.equal(message(page), expectedMessage);
      assert.equal(failureRevision(newerStatus), revision);
      if (newerFirst) await env.reply(original, {}, olderStatus);

      assertSession();
      assert.equal(message(page), expectedMessage);
      assert.equal(failureRevision(newerStatus), revision);
      assert.equal(newer.signal.aborted, false, "closing must not abort terminal transport");
      assert.equal(original.signal.aborted, false);
      assertStored(null);
      assert.equal(panel(page), undefined);
    });
  }
}

test("the newest terminal error outlives closing sidebar and two older reads", async (t) => {
  const { env, page, original, sidebar, newer, oldest } = setup(t, true);
  await env.reply(newer, {}, 503);
  const revision = failureRevision(503);
  await closeSidebar(env, sidebar);
  assert.equal(newer.signal.aborted, false);
  assert.equal(message(page), unavailable);

  await env.reply(original, {}, 401);
  assert.equal(oldest.call.signal.aborted, false);
  assert.equal(message(page), unavailable);
  assert.equal(failureRevision(503), revision);
  assert.ok(revision > oldest.revision);

  await env.reply(oldest.call, {}, 404);
  assert.equal(oldest.call.signal.aborted, false);
  assert.equal(original.signal.aborted, false);
  assert.equal(message(page), unavailable);
  assert.equal(failureRevision(503), revision);
  assertSession();
});

test("closing sidebar aborts only a pending transport, so its late 401 cannot log out", async (t) => {
  const { env, page, original, sidebar, newer } = setup(t);
  await closeSidebar(env, sidebar);
  assert.equal(newer.signal.aborted, true);
  assert.equal(original.signal.aborted, false);
  await env.reply(newer, {}, 401);
  assertSession();
  assert.equal(message(page), undefined);

  await env.reply(original, {}, 503);
  assert.equal(message(page), unavailable);
  failureRevision(503);
  assertStored(null);
});

test("older success can commit fallback rows without clearing a newer terminal error", async (t) => {
  const { env, page, original, sidebar, newer } = setup(t);
  await env.reply(newer, {}, 503);
  const revision = failureRevision(503);
  await closeSidebar(env, sidebar);
  await env.reply(original, [A, B]);
  assert.deepEqual(state().directory.rows, [A, B]);
  assert.ok(state().directory.revision < revision);
  assert.equal(failureRevision(503), revision);
  assert.equal(message(page), unavailable);
  assert.equal(original.signal.aborted, false);
  assert.equal(newer.signal.aborted, false);
  assertSession();
});

test("a fresh sidebar observer after close joins a fresh group and a newer success clears the error", async (t) => {
  const { env, page, original, sidebar, newer } = setup(t);
  await env.reply(newer, {}, 503);
  const oldRevision = failureRevision(503);
  await closeSidebar(env, sidebar);
  await env.reply(original, {}, 401);
  assertSession();
  assert.equal(message(page), unavailable);

  openSidebar(env, sidebar);
  const replacement = env.lastRequest();
  assert.notEqual(replacement, newer);
  assert.equal(replacement.signal.aborted, false);
  assert.equal(newer.signal.aborted, false);
  await env.reply(replacement, [A, B]);
  assert.equal(state().directoryFailure, null);
  assert.ok(state().directory.revision > oldRevision);
  assert.equal(message(page), undefined);
  assertStored(A);
  assert.equal(panel(page)?.props.companyId, A.id);
  assertSession();
});

test("older fallback removing the owner cannot mask the latest failure during canonicalization", async (t) => {
  const { env, page, original, sidebar, newer } = setup(t);
  await env.reply(newer, {}, 503);
  const revision = failureRevision(503);
  await closeSidebar(env, sidebar);
  await env.reply(original, [B]);
  assertStored(null);
  assert.equal(browser.location.search + browser.location.hash, "?x=3&x=4#version");
  assert.equal(failureRevision(503), revision);
  assert.equal(message(page), unavailable);
  await env.reply(env.lastRequest(), [B]);
  assert.equal(state().directoryFailure, null);
  assert.notEqual(message(page), unavailable);
});
