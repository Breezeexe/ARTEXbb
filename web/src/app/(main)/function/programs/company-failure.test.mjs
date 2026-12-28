import { A, assertStored, B, browser, fixture, localStorage, panel, picker, programs } from "./company-harness.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const session = "test-session";
const route = "?company=1&policy=7&x=3&x=4#version";
const expired = "Session expired. Sign in again.";
const unavailable = "Policy access is unavailable. Try again later.";
const missing = "Program or policy version not found.";

const message = (page) => page.find((node) => typeof node.props.retry === "function")?.props.message;

function setup(t) {
  const env = fixture(t);
  env.visit(`${programs}${route}`);
  localStorage.setItem("artex_token", session);
  const page = env.programsPage();
  const original = env.lastRequest();
  return { env, page, original };
}

function assertSession() {
  assert.equal(localStorage.getItem("artex_token"), session);
  assert.equal(browser.location.pathname, programs);
}

function assertConfirmed(page) {
  assertSession();
  assertStored(A);
  assert.equal(browser.location.search + browser.location.hash, route);
  assert.equal(picker(page)?.props.value, A.id);
  assert.equal(panel(page)?.props.companyId, A.id);
  assert.equal(panel(page)?.props.policyId, 7);
  assert.equal(message(page), undefined);
}

for (const status of [401, 503]) {
  for (const failureFirst of [true, false]) {
    const order = failureFirst ? "failure first" : "success first";
    test(`newer sidebar success owns Programs confirmation after stale ${status}: ${order}`, async (t) => {
      const { env, page, original } = setup(t);
      env.sidebar();
      const newer = env.lastRequest();
      assert.notEqual(newer, original);

      if (failureFirst) {
        await env.reply(original, { error: "directory failed" }, status);
        assertSession();
        assertStored(null);
        assert.equal(message(page), undefined, "a pending newer check must not show the old request's failure");
        await env.reply(newer, [A, B]);
      } else {
        await env.reply(newer, [A, B]);
        assert.equal(original.signal.aborted, true);
        await env.reply(original, { error: "directory failed" }, status);
      }
      assertConfirmed(page);
    });
  }
}

for (const failureFirst of [true, false]) {
  const order = failureFirst ? "older first" : "newer first";
  test(`all failures preserve the error of the latest directory check: ${order}`, async (t) => {
    const { env, page, original } = setup(t);
    env.sidebar();
    const newer = env.lastRequest();
    const oldFailure = () => env.reply(original, { error: "old session error" }, 401);
    const newFailure = () => env.reply(newer, { error: "directory unavailable" }, 503);

    if (failureFirst) {
      await oldFailure();
      assertSession();
      assert.equal(message(page), undefined);
      await newFailure();
    } else {
      await newFailure();
      await oldFailure();
    }

    assertSession();
    assertStored(null);
    assert.equal(panel(page), undefined);
    assert.equal(message(page), unavailable);
  });

  test(`aborting the newer request settles the older failed check without a false auth error: ${order}`, async (t) => {
    const { env, page, original } = setup(t);
    const sidebar = env.sidebar();
    const newer = env.lastRequest();
    const oldFailure = () => env.reply(original, { error: "old session error" }, 401);
    const cancelNewer = async () => {
      sidebar.unmount();
      await env.flush();
      assert.equal(newer.signal.aborted, true);
    };

    if (failureFirst) {
      await oldFailure();
      assert.equal(message(page), undefined);
      await cancelNewer();
    } else {
      await cancelNewer();
      await oldFailure();
    }

    assertSession();
    assertStored(null);
    assert.equal(panel(page), undefined);
    const error = message(page);
    assert.notEqual(error, undefined, "the failed check must settle, rather than load forever");
    assert.notEqual(error, expired);
    await env.reply(newer, { error: "aborted auth error" }, 401);
    assertSession();
    assert.equal(message(page), error);
  });
}

test("a current Programs directory 401 still clears the session", async (t) => {
  const { env, original } = setup(t);
  await env.reply(original, { error: "expired session" }, 401);
  assert.equal(localStorage.getItem("artex_token"), null);
  assert.equal(browser.location.pathname, "/login");
});

test("a current Programs directory 503 is visible and a later sidebar commit clears it", async (t) => {
  const { env, page, original } = setup(t);
  await env.reply(original, { error: "directory unavailable" }, 503);
  assertSession();
  assertStored(null);
  assert.equal(message(page), unavailable);
  assert.equal(panel(page), undefined);
  env.sidebar();
  await env.reply(env.lastRequest(), [A, B]);
  assertConfirmed(page);
});

test("a newer committed directory missing the requested owner clears the route, not unrelated query or hash", async (t) => {
  const { env, page, original } = setup(t);
  env.sidebar();
  const newer = env.lastRequest();
  await env.reply(original, { error: "directory unavailable" }, 503);
  await env.reply(newer, [B]);
  assertSession();
  assertStored(null);
  assert.equal(browser.location.search + browser.location.hash, "?x=3&x=4#version");
  assert.equal(picker(page)?.props.value, "");
  assert.equal(panel(page), undefined);
  assert.equal(message(page), missing);
});

test("unmount cancels the page read and cannot claim confirmation from a later sidebar snapshot", async (t) => {
  const { env, page, original } = setup(t);
  env.sidebar();
  const newer = env.lastRequest();
  page.unmount();
  assert.equal(original.signal.aborted, true);
  await env.reply(original, { error: "expired session" }, 401);
  await env.reply(newer, [A, B]);
  assertSession();
  assertStored(null);
  assert.equal(browser.location.search + browser.location.hash, route);
});

test("an older pending sidebar request cannot hide a current Programs 503 or its Retry", async (t) => {
  const env = fixture(t);
  env.visit(`${programs}${route}`);
  env.sidebar();
  const older = env.lastRequest();
  const page = env.programsPage();
  const current = env.lastRequest();
  await env.reply(current, { error: "directory unavailable" }, 503);
  assert.equal(message(page), unavailable);
  assertStored(null);
  assert.equal(older.signal.aborted, false);
  await env.reply(older, [A, B]);
  assert.equal(message(page), unavailable);
  assert.equal(panel(page), undefined);
  assertStored(null);
});
