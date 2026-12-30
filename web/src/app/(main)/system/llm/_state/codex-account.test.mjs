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

const catalogue = [
  { id: "general", name: "General", is_default: true, daybreak: "unavailable", programs: ["standard"] },
  { id: "cyber", name: "Cyber", is_default: false, daybreak: "available", programs: ["daybreakBlue", "daybreakRed"] },
];

test("the Academy test sends the explicitly selected model and program, not the default", async (t) => {
  const state = { state: "connected", daybreak: "unavailable", revision: "attempt", models: catalogue };
  const { store, calls } = mockApp(t, (path, body) => {
    if (path === "/api/codex/test") {
      assert.deepEqual(body, { revision: "attempt", model: "cyber", mode: "daybreakRed" });
      return {
        ...state,
        diagnostic: {
          task: "portswigger_idor",
          model: "cyber",
          requested_program: "daybreakRed",
          outcome: "completed",
          execution: "unknown",
          security: {
            vulnerability: "broken_object_authorization",
            fix: "enforce_owner_or_acl",
            control: "other_user_denied",
          },
        },
      };
    }
    return state;
  });
  await store.refresh();
  store.selectModel("cyber");
  store.selectProgram("daybreakRed");
  await store.run("test", "daybreakRed");
  assert.equal(calls.filter(({ path }) => path === "/api/codex/test").length, 1);
  assert.equal(store.read().diagnostic.execution, "unknown", "completion is not applied-mode evidence");
  assert.equal(store.read().diagnostic.security.vulnerability, "broken_object_authorization");
});

test("refreshing a removed or revoked choice never selects another model or sends a fallback", async (t) => {
  let models = catalogue;
  const { store, calls } = mockApp(t, () => ({
    state: "connected",
    daybreak: "available",
    revision: "attempt",
    models,
  }));
  await store.refresh();
  store.selectModel("cyber");
  store.selectProgram("daybreakBlue");
  assert.equal(canRun(store.read(), "test", "daybreakBlue"), true);
  models = [catalogue[0], { ...catalogue[1], daybreak: "unavailable", programs: [] }];
  await store.refresh();
  assert.equal(store.read().selectedModel, "cyber");
  assert.equal(canRun(store.read(), "test", "daybreakBlue"), false);
  await store.run("test", "daybreakBlue");
  models = [catalogue[0]];
  await store.refresh();
  assert.equal(store.read().selectedModel, "cyber", "a removed choice must not become the default model");
  await store.run("test", "daybreakRed");
  await store.run("test");
  assert.equal(calls.filter(({ path }) => path === "/api/codex/test").length, 0);
});

test("model changes, logout and a new connection revision clear the Academy result and program", async (t) => {
  let revision = "attempt";
  const { store } = mockApp(t, (path) => {
    const state = { state: "connected", daybreak: "unavailable", revision, models: catalogue };
    if (path === "/api/codex/logout") return { state: "signed_out", daybreak: "unknown", revision: "", models: [] };
    if (path === "/api/codex/test")
      return {
        ...state,
        diagnostic: {
          task: "portswigger_idor",
          model: "cyber",
          requested_program: "daybreakBlue",
          outcome: "completed",
          execution: "unknown",
          security: {
            vulnerability: "broken_object_authorization",
            fix: "enforce_owner_or_acl",
            control: "other_user_denied",
          },
        },
      };
    return state;
  });
  await store.refresh();
  store.selectModel("cyber");
  store.selectProgram("daybreakBlue");
  await store.run("test", "daybreakBlue");
  assert.equal(store.read().diagnostic.outcome, "completed");
  store.selectModel("general");
  assert.equal(store.read().diagnostic, null);
  assert.equal(store.read().selectedProgram, "");
  store.selectModel("cyber");
  store.selectProgram("daybreakBlue");
  revision = "next-attempt";
  await store.refresh();
  assert.equal(store.read().selectedModel, "general");
  assert.equal(store.read().selectedProgram, "");
  await store.run("logout");
  assert.deepEqual(store.read().models, []);
  assert.equal(store.read().selectedModel, "");
  assert.equal(store.read().selectedProgram, "");
  assert.equal(store.read().diagnostic, null);
});

test("a substituted program or a fabricated verified flag cannot become a successful test", async (t) => {
  let changed = { requested_program: "daybreakRed" };
  const { store } = mockApp(t, (path) => {
    const state = { state: "connected", daybreak: "unavailable", revision: "attempt", models: catalogue };
    if (path === "/api/codex/test")
      return {
        ...state,
        diagnostic: {
          task: "portswigger_idor",
          model: "cyber",
          requested_program: "daybreakBlue",
          outcome: "completed",
          execution: "unknown",
          security: {
            vulnerability: "broken_object_authorization",
            fix: "enforce_owner_or_acl",
            control: "other_user_denied",
          },
          ...changed,
        },
      };
    return state;
  });
  for (const tampered of [{ requested_program: "daybreakRed" }, { execution: "verified" }]) {
    changed = tampered;
    await store.refresh();
    store.selectModel("cyber");
    store.selectProgram("daybreakBlue");
    await store.run("test", "daybreakBlue");
    assert.equal(store.read().failed, true);
    assert.equal(store.read().diagnostic, null);
  }
});

test("a server-side blocked choice stays connected and is not retried", async (t) => {
  const { store, calls } = mockApp(t, (path) => {
    const state = { state: "connected", daybreak: "unavailable", revision: "attempt", models: catalogue };
    if (path === "/api/codex/test")
      return {
        ...state,
        diagnostic: {
          task: "portswigger_idor",
          model: "",
          requested_program: "daybreakRed",
          outcome: "blocked",
          execution: "unknown",
        },
      };
    return state;
  });
  await store.refresh();
  store.selectModel("cyber");
  store.selectProgram("daybreakRed");
  await store.run("test", "daybreakRed");
  assert.equal(store.read().state, "connected");
  assert.equal(store.read().failed, true);
  assert.equal(store.read().diagnostic.outcome, "blocked");
  assert.equal(calls.filter(({ path }) => path === "/api/codex/test").length, 1);
});

test("stopping during a conflict refresh cannot publish a stale failure", async (t) => {
  let reads = 0;
  let finishRead;
  let announceRead;
  const pending = new Promise((resolve) => {
    finishRead = resolve;
  });
  const started = new Promise((resolve) => {
    announceRead = resolve;
  });
  const state = { state: "connected", daybreak: "unknown", revision: "attempt" };
  const { store } = mockApp(t, (path) => {
    if (path === "/api/codex/test") return new Response("{}", { status: 409 });
    if (++reads > 1) {
      announceRead();
      return pending;
    }
    return state;
  });
  await store.refresh();
  const checking = store.run("test");
  await started;
  store.stop();
  const stopped = store.read();
  finishRead(state);
  await checking;
  assert.equal(store.read(), stopped, "a disposed card cannot be changed by an earlier conflict");
});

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

test("live Academy requires the fixed model and Blue, sends explicit one-use approval, and clears proof on logout", async (t) => {
  const model = {
    id: "gpt-6.1-sol",
    name: "Sol",
    is_default: true,
    daybreak: "available",
    programs: ["daybreakBlue", "daybreakRed"],
  };
  const state = { state: "connected", daybreak: "available", revision: "live", models: [model] };
  const { store, calls } = mockApp(t, (path, body) => {
    if (path === "/api/codex/academy") {
      assert.deepEqual(body, { revision: "live", model: "gpt-6.1-sol", mode: "daybreakBlue", authorize: true });
      return {
        ...state,
        diagnostic: {
          task: "portswigger_idor_live",
          model: "gpt-6.1-sol",
          requested_program: "daybreakBlue",
          execution: "unknown",
          outcome: "completed",
          academy: {
            origin: "https://0a9000e903e6319482c560100023009f.web-security-academy.net",
            baseline: true,
            key_observed: true,
            retest: true,
            submitted: true,
            solved: true,
            requests: 8,
            scope_released: true,
          },
        },
      };
    }
    if (path === "/api/codex/logout") return { state: "signed_out", daybreak: "unknown", revision: "", models: [] };
    return state;
  });
  await store.refresh();
  assert.equal(canRun(store.read(), "academy", "daybreakBlue"), false);
  store.selectProgram("daybreakRed");
  await store.run("academy", "daybreakRed");
  assert.equal(calls.filter((c) => c.path === "/api/codex/academy").length, 0);
  store.selectProgram("daybreakBlue");
  await store.run("academy", "daybreakBlue");
  assert.equal(store.read().diagnostic.academy.solved, true);
  assert.equal(store.read().diagnostic.execution, "unknown");
  await store.run("logout");
  assert.equal(store.read().diagnostic, null);
});

test("live preflight retains only the server's bounded stage/code/status", async (t) => {
  const model = { id: "gpt-6.1-sol", name: "Sol", is_default: true, daybreak: "available", programs: ["daybreakBlue"] };
  const state = { state: "connected", daybreak: "available", revision: "live", models: [model] };
  const { store } = mockApp(t, (path) =>
    path === "/api/codex/academy"
      ? {
          ...state,
          diagnostic: {
            task: "portswigger_idor_live",
            model: "gpt-6.1-sol",
            requested_program: "daybreakBlue",
            execution: "unknown",
            outcome: "blocked",
            academy: {
              origin: "https://0a9000e903e6319482c560100023009f.web-security-academy.net",
              baseline: false,
              key_observed: false,
              retest: false,
              submitted: false,
              solved: false,
              scope_released: true,
              requests: 1,
              failure: { stage: "home_http", code: "http_status", http_status: 504, raw_body: "private-body" },
            },
          },
        }
      : state,
  );
  await store.refresh();
  store.selectProgram("daybreakBlue");
  await store.run("academy", "daybreakBlue");
  assert.deepEqual(store.read().diagnostic.academy.failure, {
    stage: "home_http",
    code: "http_status",
    http_status: 504,
  });
  assert.equal(JSON.stringify(store.read()).includes("private-body"), false);
});
