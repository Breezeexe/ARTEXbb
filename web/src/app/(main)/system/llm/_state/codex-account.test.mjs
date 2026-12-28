import { canRun, createCodexAccount } from "./codex-account.ts";
import assert from "node:assert/strict";
import { test } from "node:test";

function mockApp(t, respond) {
  const calls = [];
  const original = globalThis.fetch;
  globalThis.fetch = async (path, init) => {
    const body = init.body ? JSON.parse(init.body) : undefined;
    calls.push({ path, method: init.method, body, cache: init.cache });
    const result = await respond(path, body, init);
    return result instanceof Response ? result : Response.json(result);
  };
  t.after(() => {
    globalThis.fetch = original;
  });
  return { store: createCodexAccount(), calls };
}

test("starts and cancels device authorization without retaining the code in status", async (t) => {
  let state = { state: "signed_out", daybreak: "unknown", revision: "" };
  const { store, calls } = mockApp(t, (path, body) => {
    if (path === "/api/codex/login") {
      assert.deepEqual(body, {});
      state = { state: "signing_in", daybreak: "unknown", revision: "attempt-1" };
      return { ...state, user_code: "ABCD-1234", access_token: "do-not-read" };
    }
    if (path === "/api/codex/cancel") {
      assert.deepEqual(body, { revision: "attempt-1" });
      state = { state: "signed_out", daybreak: "unknown", revision: "" };
    }
    return state;
  });
  await store.refresh();
  await store.run("login");
  assert.equal(store.read().userCode, "ABCD-1234");
  assert.doesNotMatch(JSON.stringify(store.read()), /do-not-read/);
  await store.refresh();
  assert.equal(store.read().userCode, "ABCD-1234", "same pending attempt keeps its displayed code");
  await store.run("cancel");
  assert.equal(store.read().state, "signed_out");
  assert.equal(store.read().userCode, null);
  assert.deepEqual(
    calls.map(({ method, path, cache }) => [method, path, cache]),
    [
      ["GET", "/api/codex/account", "no-store"],
      ["POST", "/api/codex/login", "no-store"],
      ["GET", "/api/codex/account", "no-store"],
      ["POST", "/api/codex/cancel", "no-store"],
    ],
  );
});

test("standard test uses the current connection explicitly and drops its reply on logout", async (t) => {
  let state = { state: "connected", daybreak: "available", revision: "attempt-2" };
  const { store, calls } = mockApp(t, (path, body) => {
    if (path === "/api/codex/test") {
      assert.deepEqual(body, { mode: "standard", revision: "attempt-2" });
      return { ...state, answer: "4" };
    }
    if (path === "/api/codex/logout") {
      assert.deepEqual(body, { revision: "attempt-2" });
      state = { state: "signed_out", daybreak: "unknown", revision: "" };
    }
    return state;
  });
  await store.refresh();
  assert.equal(store.read().daybreak, "available");
  await store.run("test");
  assert.equal(store.read().answer, "4");
  await store.run("logout");
  assert.equal(store.read().state, "signed_out");
  assert.equal(store.read().daybreak, "unknown");
  assert.equal(store.read().answer, null);
  await store.run("test");
  assert.equal(calls.filter(({ path }) => path === "/api/codex/test").length, 1, "no test without an account");
});

test("sign out stays enabled during a test and ignores its late reply even if fetch ignores abort", async (t) => {
  const connected = { state: "connected", daybreak: "available", revision: "attempt-1" };
  let finishTest;
  let testSignal;
  const pendingTest = new Promise((resolve) => {
    finishTest = resolve;
  });
  const { store, calls } = mockApp(t, (path, body, init) => {
    if (path === "/api/codex/test") {
      testSignal = init.signal;
      return pendingTest;
    }
    if (path === "/api/codex/logout") {
      assert.deepEqual(body, { revision: "attempt-1" });
      return { state: "signed_out", daybreak: "unknown", revision: "" };
    }
    return connected;
  });

  await store.refresh();
  const late = store.run("test");
  const signOutEnabled = canRun(store.read(), "logout");
  await store.run("logout");
  const afterLogout = store.read();
  finishTest({ ...connected, answer: "4" });
  await late;

  assert.equal(signOutEnabled, true);
  assert.equal(testSignal.aborted, true);
  assert.equal(afterLogout.state, "signed_out");
  assert.equal(afterLogout.daybreak, "unknown");
  assert.equal(afterLogout.answer, null);
  assert.equal(store.read(), afterLogout, "the late test must not publish any state");
  assert.deepEqual(
    calls.map(({ path }) => path),
    ["/api/codex/account", "/api/codex/test", "/api/codex/logout"],
  );
});

test("logout aborts an older status read, which cannot restore the old Daybreak access", async (t) => {
  let readCount = 0;
  let finishOldRead;
  const old = new Promise((resolve) => {
    finishOldRead = resolve;
  });
  const connected = { state: "connected", daybreak: "available", revision: "attempt-1" };
  const { store } = mockApp(t, (path) => {
    if (path === "/api/codex/logout") return { state: "signed_out", daybreak: "unknown", revision: "" };
    if (++readCount > 1) return old;
    return connected;
  });
  await store.refresh();
  const late = store.refresh();
  await store.run("logout");
  finishOldRead(connected);
  await late;
  assert.equal(store.read().state, "signed_out");
  assert.equal(store.read().daybreak, "unknown");
});

test("conflict refreshes the new revision without replaying the old test", async (t) => {
  let revision = "attempt-1";
  const { store, calls } = mockApp(t, (path, body) => {
    if (path === "/api/codex/test") {
      assert.equal(body.revision, "attempt-1");
      revision = "attempt-2";
      return Response.json({ error: "secret detail" }, { status: 409 });
    }
    return { state: "connected", daybreak: "unavailable", revision };
  });
  await store.refresh();
  await store.run("test");
  assert.equal(store.read().revision, "attempt-2");
  assert.equal(store.read().daybreak, "unavailable");
  assert.equal(store.read().answer, null);
  assert.doesNotMatch(JSON.stringify(store.read()), /secret detail/);
  assert.deepEqual(
    calls.map(({ path }) => path),
    ["/api/codex/account", "/api/codex/test", "/api/codex/account"],
  );
});

test("session expiry clears displayed access and enables a new login", async (t) => {
  let state = { state: "connected", daybreak: "available", revision: "attempt-1" };
  const { store } = mockApp(t, (path) => {
    if (path === "/api/codex/login") {
      state = { state: "signing_in", daybreak: "unknown", revision: "attempt-2" };
      return { ...state, user_code: "BCDE-4567" };
    }
    return state;
  });
  await store.refresh();
  state = { state: "expired", daybreak: "unknown", revision: "attempt-1" };
  await store.refresh();
  assert.equal(store.read().state, "expired");
  assert.equal(store.read().daybreak, "unknown");
  await store.run("login");
  assert.equal(store.read().state, "signing_in");
  assert.equal(store.read().userCode, "BCDE-4567");
});
