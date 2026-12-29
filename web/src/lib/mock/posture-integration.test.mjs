import assert from "node:assert/strict";
import test from "node:test";

process.env.NEXT_PUBLIC_MOCK = "1";
const events = [];
globalThis.window = {
  dispatchEvent: (event) => events.push(event.type),
  localStorage: { getItem: () => null },
  navigator: { languages: ["en"], language: "en" },
};
globalThis.Event = class {
  constructor(type) {
    this.type = type;
  }
};

const { api, http, TARGET_GATE_POSTURE_REFRESH_EVENT } = await import("../api.ts");
const { getMockTargetGatePosture } = await import("./handler.ts");

test("mock task mutations refresh truthful posture", async () => {
  const initial = await http("/target-gate/posture");
  assert.equal(initial.ungated_unfinished_tasks, 1);
  assert.equal(initial.explicit_opt_out_tasks, 1);

  const created = await http("/tasks", {
    method: "POST",
    body: JSON.stringify({ name: "gate demo", description: "gate demo", goal: "fixture", target_gate: false }),
  });
  let posture = await http("/target-gate/posture");
  assert.equal(posture.ungated_unfinished_tasks, 2);
  assert.equal(posture.explicit_opt_out_tasks, 2);

  await http(`/tasks/${created.id}`, { method: "PATCH", body: JSON.stringify({ target_gate: true }) });
  posture = await http("/target-gate/posture");
  assert.equal(posture.ungated_unfinished_tasks, 1);
  assert.equal(posture.explicit_opt_out_tasks, 1);

  await http(`/tasks/${created.id}/control`, { method: "POST", body: JSON.stringify({ action: "pause" }) });
  await http(`/tasks/${created.id}`, { method: "DELETE", body: JSON.stringify({}) });
  posture = await http("/target-gate/posture");
  assert.equal(posture.ungated_unfinished_tasks, 1);
  assert.equal(posture.explicit_opt_out_tasks, 1);

  const automatic = await http("/tasks", {
    method: "POST",
    body: JSON.stringify({ name: "auto gate demo", description: "auto gate demo", goal: "fixture" }),
  });
  posture = await http("/target-gate/posture");
  assert.equal(posture.ungated_unfinished_tasks, 2);
  assert.equal(posture.explicit_opt_out_tasks, 1);
  await http(`/tasks/${automatic.id}`, { method: "DELETE", body: JSON.stringify({}) });
  await assert.rejects(http("/tasks/missing", { method: "PATCH", body: JSON.stringify({ target_gate: false }) }));
  assert.deepEqual(events, Array(6).fill(TARGET_GATE_POSTURE_REFRESH_EVENT));
});

test("mock posture counts unfinished off tasks and only explicit opt-outs", () => {
  const tasks = [
    { status: "created", target_gate: false, target_gate_opt_out: false },
    { status: "paused", target_gate: false, target_gate_opt_out: true },
    { status: "running", target_gate: true, target_gate_opt_out: false },
    { status: "done", target_gate: false, target_gate_opt_out: true },
    { status: "failed", target_gate: false, target_gate_opt_out: true },
    { status: "timeout", target_gate: false, target_gate_opt_out: true },
  ];
  const posture = getMockTargetGatePosture(tasks);
  assert.equal(posture.ungated_unfinished_tasks, 2);
  assert.equal(posture.explicit_opt_out_tasks, 1);
  assert.match(posture.observed_at, /^\d{4}-\d{2}-\d{2}T/);
});

test("mock posture never reports false zero for an unfinished task with unknown gate", () => {
  assert.throws(() => getMockTargetGatePosture([{ status: "running" }]), /unknown target gate/i);
});

test("mock posture recomputes after gate changes and task removal", () => {
  const task = { status: "running", target_gate: true, target_gate_opt_out: false };
  const tasks = [task];
  assert.equal(getMockTargetGatePosture(tasks).ungated_unfinished_tasks, 0);
  task.target_gate = false;
  task.target_gate_opt_out = true;
  assert.equal(getMockTargetGatePosture(tasks).explicit_opt_out_tasks, 1);
  tasks.pop();
  assert.equal(getMockTargetGatePosture(tasks).ungated_unfinished_tasks, 0);
});

test("mock rejects obsolete task and conversation mutations before changing state", async (t) => {
  const before = events.length;
  const task = await api.createTask({ name: "original", description: "fixture", goal: "fixture", targetGate: true });
  t.after(() => api.deleteTask(task.id));
  const conv = await api.createConversation("auto", "original");
  t.after(() => api.deleteConversation(conv.id));

  const taskCount = (await api.tasks()).tasks.length;
  const conversationCount = (await api.conversations()).length;
  const postures = await http("/target-gate/posture");
  assert(!Object.hasOwn(task, "turbo"));
  assert(!Object.hasOwn(conv, "turbo"));
  assert(!Object.hasOwn(postures, "turbo_unfinished_tasks"));
  for (const [path, method, body] of [
    ["/tasks", "POST", { description: "fixture", goal: "fixture", Turbo: null }],
    ["/conversations", "POST", { agent_key: "auto", turbo: false }],
    [`/tasks/${task.id}`, "PATCH", { name: "must not change", target_gate: false, TURBO: true }],
    [`/tasks/${task.id}/`, "PATCH", { target_gate: false, Turbo: null }],
    [`/conversations/${conv.id}`, "PATCH", { title: "must not change", target_gate: true, turbo: true }],
    [`/conversations/${conv.id}/`, "PATCH", { target_gate: true, Turbo: null }],
    [`/conversations/${conv.id}/profile`, "PATCH", { llm_profile_id: 3, turbo: true }],
    [`/conversations//${conv.id}/profile/`, "PATCH", { llm_profile_id: 3, Turbo: null }],
  ]) {
    await assert.rejects(http(path, { method, body: JSON.stringify(body) }), { status: 400 });
  }
  assert.equal((await api.tasks()).tasks.length, taskCount);
  assert.deepEqual(await api.task(task.id), task);
  const conversations = await api.conversations();
  assert.equal(conversations.length, conversationCount);
  assert.deepEqual(
    conversations.find((row) => row.id === conv.id),
    { ...conv, running: false },
  );
  assert.equal(events.length, before + 1);
});

test("mock reads historical authorship but cannot filter or issue it as a decision", async () => {
  const history = await api.interceptHistory();
  const historical = history.find((row) => row.decided_by === "turbo");
  assert.equal(historical?.status, "allowed");
  const detail = await api.interceptDetail(historical.id);
  assert.equal(detail.decided_by, "turbo");
  const paged = (await api.interceptHistoryPage()).items.find((row) => row.id === historical.id);
  assert.equal(paged?.decided_by, "turbo");

  // Mutating a client-side read must not rewrite persisted mock history.
  for (const copy of [historical, detail, paged]) copy.decided_by = "human";
  assert.equal((await api.interceptDetail(historical.id)).decided_by, "turbo");
  await assert.rejects(http("/intercept/history?decided_by=turbo"), { status: 400 });
  const pending = await http("/intercept/pending");
  assert(!pending.pending.some((row) => row.id === historical.id));
  await assert.rejects(
    http(`/intercept/pending/${historical.id}/decide`, {
      method: "POST",
      body: JSON.stringify({ decision: "denied" }),
    }),
    /already processed/,
  );
  assert.equal((await api.interceptDetail(historical.id)).decided_by, "turbo");

  const row = pending.pending.find((item) => item.status === "pending");
  assert(row);
  await http(`/intercept/pending/${row.id}/decide`, {
    method: "POST",
    body: JSON.stringify({ decision: "denied", decided_by: "turbo" }),
  });
  assert.equal((await api.interceptDetail(row.id)).decided_by, "human");
});

test("Stop leaves a durable final task state in the demo instead of pausing it", async (t) => {
  const task = await api.createTask({ name: "stop demo", description: "local fixture", goal: "fixture" });
  t.after(() => api.deleteTask(task.id));
  await api.controlTask(task.id, "pause");

  const stopped = await api.controlTask(task.id, "stop");
  assert.deepEqual(stopped, {
    id: task.id,
    status: "stopped",
    paused: false,
    queued: false,
    stop_reason: "operator_stop",
  });
  const persisted = await api.task(task.id);
  assert.equal(persisted.status, "stopped");
  assert.equal(persisted.stop_reason, "operator_stop");
  assert.equal(persisted.description, "local fixture");
  assert.deepEqual(await api.controlTask(task.id, "stop"), stopped);
  await assert.rejects(api.controlTask(task.id, "resume"), /final state/);
  assert.deepEqual(await api.task(task.id), persisted);
});
