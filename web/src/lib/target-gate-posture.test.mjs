import ts from "typescript";

import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import test from "node:test";
import vm from "node:vm";

const sourceURL = new URL("./target-gate-posture.ts", import.meta.url);
const require = createRequire(sourceURL);
const code = ts.transpileModule(readFileSync(sourceURL, "utf8"), {
  compilerOptions: { module: ts.ModuleKind.CommonJS },
}).outputText;
const context = { exports: {}, require, AbortController, setTimeout, clearTimeout, Promise, Error };
vm.runInNewContext(code, context, { filename: "target-gate-posture.js" });
const { createPostureRefresher, readPostureCounts } = context.exports;
const neverSettles = () => new Promise(() => undefined);

test("a hung initial request becomes unavailable within the deadline", async () => {
  let signal;
  let unavailable = 0;
  const refresher = createPostureRefresher(
    (receivedSignal) => {
      signal = receivedSignal;
      return neverSettles();
    },
    () => assert.fail("hung request must not produce a posture"),
    () => unavailable++,
    10,
  );
  await refresher.refresh();
  assert.equal(unavailable, 1);
  assert.equal(signal.aborted, true);
  refresher.dispose();
});

test("a hung refresh replaces an old value with unavailable", async () => {
  let calls = 0;
  let state = "loading";
  const refresher = createPostureRefresher(
    () => (++calls === 1 ? Promise.resolve({ count: 2 }) : neverSettles()),
    (value) => {
      state = `ready:${value.count}`;
    },
    () => {
      state = "unavailable";
    },
    10,
  );
  await refresher.refresh();
  assert.equal(state, "ready:2");
  await refresher.refresh();
  assert.equal(state, "unavailable");
  refresher.dispose();
});

test("a mutation queued behind a hung request gets a fresh read", async () => {
  let calls = 0;
  let resolveFresh;
  let unavailable = 0;
  const fresh = new Promise((resolve) => {
    resolveFresh = resolve;
  });
  const refresher = createPostureRefresher(
    () => (++calls === 1 ? neverSettles() : Promise.resolve({ count: 0 })),
    (value) => resolveFresh(value.count),
    () => unavailable++,
    10,
  );
  const first = refresher.refresh();
  void refresher.refresh(); // successful gate mutation while the first GET is in flight
  await first;
  assert.equal(await fresh, 0);
  assert.equal(calls, 2);
  assert.equal(unavailable, 1);
  refresher.dispose();
});

process.env.NEXT_PUBLIC_MOCK = "0";
const events = [];
let responseStatus = 200;
globalThis.window = {
  dispatchEvent: (event) => events.push(event.type),
  localStorage: { getItem: () => null },
  navigator: { languages: ["en"], language: "en" },
};
globalThis.localStorage = window.localStorage;
globalThis.Event = class {
  constructor(type) {
    this.type = type;
  }
};
globalThis.fetch = async () => ({
  status: responseStatus,
  ok: responseStatus < 400,
  json: async () => (responseStatus < 400 ? { ok: true } : { error: "fixture failure" }),
});

const { api, http, TARGET_GATE_POSTURE_REFRESH_EVENT } = await import("./api.ts");

test("successful direct task revival paths refresh posture, failed mutations do not", async () => {
  for (const [method, path] of [
    ["POST", "/tasks/7/goals"],
    ["PATCH", "/tasks/7/goals/4"],
    ["POST", "/tasks/7/intents/3/rerun"],
    ["POST", "/tasks/7/intents/rerun-blocked"],
    ["POST", "/exploration/findings/8/deepen"],
  ]) {
    await http(path, { method });
  }
  assert.deepEqual(events, Array(5).fill(TARGET_GATE_POSTURE_REFRESH_EVENT));
  responseStatus = 500;
  await assert.rejects(http("/tasks/7/goals", { method: "POST" }), /fixture failure/);
  assert.equal(events.length, 5);
});

test("posture counts validate only the target gate data", () => {
  const gate = { ungated_unfinished_tasks: 2, explicit_opt_out_tasks: 1 };
  assert.deepEqual({ ...readPostureCounts(gate) }, { ungated: 2, optedOut: 1 });
  assert.deepEqual({ ...readPostureCounts({ ...gate, turbo_unfinished_tasks: 3 }) }, { ungated: 2, optedOut: 1 });
  assert.equal(readPostureCounts({ ungated_unfinished_tasks: 1, explicit_opt_out_tasks: 2 }), null);
  assert.equal(readPostureCounts({ ungated_unfinished_tasks: "1", explicit_opt_out_tasks: 0 }), null);
});

test("task and conversation API mutations omit the retired key on the wire", async (t) => {
  const requests = [];
  // The retired top-level option returns 400 on WP-04. Exercise the real
  // client serialization (not mockHandle), including untyped extras at runtime.
  t.mock.method(globalThis, "fetch", async (path, init) => {
    const body = JSON.parse(init.body);
    requests.push([init.method, path, body]);
    if (Object.keys(body).some((key) => key.toLowerCase() === "turbo")) {
      return Response.json({ error: "unsupported task or conversation option" }, { status: 400 });
    }
    return Response.json({ ok: true }, { status: init.method === "POST" && path === "/api/tasks" ? 201 : 200 });
  });

  await api.createTask({ description: "fixture", goal: "fixture", targetGate: false, turbo: true });
  await api.updateTask("7", { name: "renamed", pinned: false, TURBO: true });
  await api.renameTask("7", "task");
  await api.pinTask("7", true);
  await api.setTaskTargetGate("7", false);
  await api.createConversation("auto", "conversation", 3);
  await api.updateConversation(12, { title: "renamed", pinned: false, turbo: true });
  await api.renameConversation(12, "conversation");
  await api.pinConversation(12, true);
  await api.updateConversationProfile(12, null);

  assert.deepEqual(requests, [
    [
      "POST",
      "/api/tasks",
      {
        name: "",
        category_id: null,
        description: "fixture",
        goal: "fixture",
        llm_profile_ids: [],
        llm_rotate: false,
        source_task_ids: [],
        company_ids: [],
        timeout_seconds: 0,
        seed_first_intent: false,
        plan_heartbeat_seconds: 0,
        coverage_enabled: true,
        intercept_rules: [],
        credentials: [],
        target_gate: false,
      },
    ],
    ["PATCH", "/api/tasks/7", { name: "renamed", pinned: false }],
    ["PATCH", "/api/tasks/7", { name: "task" }],
    ["PATCH", "/api/tasks/7", { pinned: true }],
    ["PATCH", "/api/tasks/7", { target_gate: false }],
    ["POST", "/api/conversations", { agent_key: "auto", title: "conversation", llm_profile_id: 3 }],
    ["PATCH", "/api/conversations/12", { title: "renamed", pinned: false }],
    ["PATCH", "/api/conversations/12", { title: "conversation" }],
    ["PATCH", "/api/conversations/12", { pinned: true }],
    ["PATCH", "/api/conversations/12/profile", { llm_profile_id: null }],
  ]);
});

test("an untyped historical actor does not become an approval filter on the wire", async (t) => {
  const paths = [];
  t.mock.method(globalThis, "fetch", async (path) => {
    paths.push(path);
    return Response.json({ items: [] });
  });
  await api.interceptHistoryPage(2, 20, { decided_by: "turbo" });
  await api.interceptTaskPage("7", 1, 25, { decided_by: "human" });
  assert.deepEqual(paths, [
    "/api/intercept/history?page=2&size=20",
    "/api/intercept/task/7?page=1&size=25&decided_by=human",
  ]);
});
