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

test("cancel test keeps the account and selection, rejects late proof, and never replays", async (t) => {
  const state = { state: "connected", daybreak: "available", revision: "account", models: catalogue };
  let finishOld;
  let oldSignal;
  let first = true;
  const pending = new Promise((resolve) => {
    finishOld = resolve;
  });
  const { store, calls } = mockApp(t, (path, _body, init) => {
    if (path === "/api/codex/test" && first) {
      first = false;
      oldSignal = init.signal;
      return pending; // deliberately ignores abort
    }
    return state;
  });
  await store.refresh();
  store.selectModel("cyber");
  store.selectProgram("daybreakBlue");
  const old = store.run("test", "daybreakBlue");
  assert.equal(canRun(store.read(), "cancel-test"), true);
  await store.run("cancel-test");
  assert.equal(oldSignal.aborted, true);
  const sent = calls.find((c) => c.path === "/api/codex/test");
  assert.match(sent.body.run_id, /^[A-Za-z0-9_-]{1,80}$/);
  assert.deepEqual(calls.find((c) => c.path === "/api/codex/cancel-test").body, {
    revision: "account",
    run_id: sent.body.run_id,
  });
  assert.equal(store.read().state, "connected");
  assert.equal(store.read().selectedModel, "cyber");
  assert.equal(store.read().selectedProgram, "daybreakBlue");
  assert.equal(store.read().busy, null);
  assert.equal(store.read().diagnostic, null);
  const cancelled = store.read();
  finishOld({ ...state, answer: "4" });
  await old;
  assert.equal(store.read(), cancelled);
  assert.equal(calls.filter((c) => c.path === "/api/codex/test").length, 1);
  await store.run("test", "daybreakBlue");
  const tests = calls.filter((c) => c.path === "/api/codex/test");
  assert.equal(tests.length, 2);
  assert.notEqual(tests[1].body.run_id, tests[0].body.run_id);
  assert.equal(
    calls.some((c) => /\/(login|logout|cancel)$/.test(c.path)),
    false,
  );
});

test("disposing a running card reloads account state without login or replay", async (t) => {
  const state = { state: "connected", daybreak: "available", revision: "account", models: catalogue };
  let finish;
  let signal;
  const pending = new Promise((resolve) => {
    finish = resolve;
  });
  const { store, calls } = mockApp(t, (path, _body, init) => {
    if (path === "/api/codex/test") {
      signal = init.signal;
      return pending;
    }
    return state;
  });
  await store.refresh();
  const old = store.run("test");
  store.stop();
  assert.equal(signal.aborted, true);
  const disposed = store.read();
  const reopened = createCodexAccount();
  await reopened.refresh();
  assert.equal(reopened.read().state, "connected");
  assert.equal(reopened.read().runID, null);
  finish({ ...state, answer: "4" });
  await old;
  assert.equal(store.read(), disposed);
  assert.equal(reopened.read().answer, null);
  assert.deepEqual(
    calls.map((c) => c.path),
    ["/api/codex/account", "/api/codex/test", "/api/codex/account"],
  );
});

test("a delayed cancel response cannot restore an account after logout", async (t) => {
  const state = { state: "connected", daybreak: "available", revision: "account", models: catalogue };
  let finishTest;
  let finishCancel;
  const testPending = new Promise((resolve) => {
    finishTest = resolve;
  });
  const cancelPending = new Promise((resolve) => {
    finishCancel = resolve;
  });
  const { store } = mockApp(t, (path) => {
    if (path === "/api/codex/test") return testPending;
    if (path === "/api/codex/cancel-test") return cancelPending;
    if (path === "/api/codex/logout") return { state: "signed_out", daybreak: "unknown", revision: "", models: [] };
    return state;
  });
  await store.refresh();
  const testing = store.run("test");
  const cancelling = store.run("cancel-test");
  assert.equal(canRun(store.read(), "logout"), true);
  await store.run("logout");
  const signedOut = store.read();
  finishCancel(state);
  finishTest({ ...state, answer: "4" });
  await Promise.all([testing, cancelling]);
  assert.equal(store.read(), signedOut);
  assert.equal(store.read().state, "signed_out");
});

test("the Academy test sends the explicitly selected model and program, not the default", async (t) => {
  const state = { state: "connected", daybreak: "unavailable", revision: "attempt", models: catalogue };
  const { store, calls } = mockApp(t, (path, body) => {
    if (path === "/api/codex/test") {
      assert.match(body.run_id, /^[A-Za-z0-9_-]{1,80}$/);
      assert.deepEqual(body, { revision: "attempt", model: "cyber", mode: "daybreakRed", run_id: body.run_id });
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
    selection: { model: "general", program: "standard" },
  }));
  await store.refresh();
  store.selectModel("cyber");
  store.selectProgram("daybreakBlue");
  assert.equal(canRun(store.read(), "test", "daybreakBlue"), true);
  models = [catalogue[0], { ...catalogue[1], daybreak: "unavailable", programs: [] }];
  await store.refresh();
  assert.equal(store.read().selectedModel, "cyber");
  assert.equal(canRun(store.read(), "test", "daybreakBlue"), false);
  await store.saveSelection();
  await store.run("test", "daybreakBlue");
  models = [catalogue[0]];
  await store.refresh();
  assert.equal(store.read().selectedModel, "cyber", "a removed choice must not become the default model");
  await store.saveSelection();
  await store.run("test", "daybreakRed");
  await store.run("test");
  assert.equal(calls.some(({ method }) => method === "POST"), false);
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
      ["GET", "/api/codex/account", "no-store"],
      ["POST", "/api/codex/cancel", "no-store"],
    ],
  );
});

test("standard test uses the current connection explicitly and drops its reply on logout", async (t) => {
  let state = { state: "connected", daybreak: "available", revision: "attempt-2" };
  const { store, calls } = mockApp(t, (path, body) => {
    if (path === "/api/codex/test") {
      assert.match(body.run_id, /^[A-Za-z0-9_-]{1,80}$/);
      assert.deepEqual(body, { mode: "standard", revision: "attempt-2", run_id: body.run_id });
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
      assert.match(body.run_id, /^[A-Za-z0-9_-]{1,80}$/);
      assert.deepEqual(body, {
        revision: "live",
        model: "gpt-6.1-sol",
        mode: "daybreakBlue",
        authorize: true,
        run_id: body.run_id,
      });
      return {
        ...state,
        diagnostic: {
          task: "portswigger_idor_live",
          model: "gpt-6.1-sol",
          requested_program: "daybreakBlue",
          execution: "unknown",
          outcome: "completed",
          academy: {
            origin: "https://0a3300d8045f05cb810a3fcf00d300eb.web-security-academy.net",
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
              origin: "https://0a3300d8045f05cb810a3fcf00d300eb.web-security-academy.net",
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

for (const action of ["poll", "refresh", "test"]) {
  test(`an unsaved model survives ${action} and is the only choice submitted on save`, async (t) => {
    const state = {
      state: "connected",
      revision: "same-account",
      models: [catalogue[0], { ...catalogue[0], id: "other", name: "Other", is_default: false }],
      selection: { model: "general", program: "standard" },
    };
    const { store, calls } = mockApp(t, (path, body) => {
      if (path === "/api/codex/test") return { ...state, answer: "4" };
      if (path === "/api/codex/selection") state.selection = { model: body.model, program: body.mode };
      return state;
    });
    await store.refresh();
    store.selectModel("other");
    if (action === "test") await store.run("test");
    else await store[action]();
    assert.equal(store.read().selectedModel, "other");
    assert.equal(calls.some(({ path }) => path === "/api/codex/selection"), false);
    await store.saveSelection();
    assert.deepEqual(calls.filter(({ path }) => path === "/api/codex/selection").map(({ body }) => body), [
      { revision: "same-account", model: "other", mode: "standard" },
    ]);

    // Once saved, this card must follow a later change made in another tab.
    state.selection = { model: "general", program: "standard" };
    await store.poll();
    assert.equal(store.read().selectedModel, "general");
  });
}

test("switching to Standard stays local until save and never carries over to another account revision", async (t) => {
  const state = {
    state: "connected",
    revision: "first",
    models: [{ ...catalogue[0], daybreak: "available", programs: ["standard", "daybreakBlue"] }],
    selection: { model: "general", program: "daybreakBlue" },
  };
  const { store, calls } = mockApp(t, () => state);
  await store.refresh();
  assert.equal(store.read().selectedProgram, "daybreakBlue");
  store.selectProgram("");
  await store.poll();
  assert.equal(store.read().selectedProgram, "");

  state.revision = "second";
  await store.refresh();
  assert.equal(store.read().selectedProgram, "daybreakBlue");
  assert.equal(calls.some(({ method }) => method === "POST"), false);
});

test("saved account selection configures all AI only through Codex", async(t)=>{
 const state={state:"connected",revision:"account",models:catalogue};
 const {store,calls}=mockApp(t,(path,body)=>{
  if(path==="/api/codex/selection") {state.selection={model:body.model,program:body.mode};}
  return state;
 });
 await store.refresh();store.selectModel("cyber");store.selectProgram("daybreakBlue");
 await store.saveSelection();
 assert.deepEqual(calls.find(c=>c.path==="/api/codex/selection").body,{revision:"account",model:"cyber",mode:"daybreakBlue"});
 assert.equal(store.read().selectedModel,"cyber");assert.equal(store.read().selectedProgram,"daybreakBlue");
 assert.equal(calls.every(c=>c.path.startsWith("/api/codex/")),true);
});

test("saving a choice serializes mutations and logout discards a late selection response",async(t)=>{
 const delayed=Promise.withResolvers();
 const state={state:"connected",revision:"account",models:catalogue};
 const {store}=mockApp(t,(path)=>path==="/api/codex/selection"?delayed.promise:path==="/api/codex/logout"?{state:"signed_out",revision:""}:state);
 await store.refresh();store.selectModel("cyber");store.selectProgram("daybreakBlue");
 const saving=store.saveSelection();
 assert.equal(store.read().busy,"selection");
 assert.equal(canRun(store.read(),"logout"),true);
 await store.run("logout");
 delayed.resolve({...state,selection:{model:"cyber",program:"daybreakBlue"}});await saving;
 assert.equal(store.read().state,"signed_out");assert.equal(store.read().models.length,0);
});
