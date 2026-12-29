import { act, createElement } from "react";

import { JSDOM } from "jsdom";

import { ApprovalRecords } from "@/components/approval-records";
import { Transcript } from "@/components/transcript";
import { api } from "@/lib/api";

import { approvalRecordsReducer, initialApprovalRecordsState } from "./approval-records.reducer.ts";
import assert from "node:assert/strict";
import test from "node:test";

const reduce = (actions, state = initialApprovalRecordsState) => actions.reduce(approvalRecordsReducer, state);

const row = (id, extra = {}) => ({
  id,
  agent_name: "a",
  tool_name: "Bash",
  tool_input: {},
  status: "pending",
  reason: "",
  created_at: "",
  conv_title: "",
  conv_agent_key: "",
  rule_name: "",
  ...extra,
});

test("loadSettled keeps old rows when the history request failed", () => {
  const s = reduce([
    {
      type: "loadSettled",
      history: { ok: true, value: { items: [row(1)], total: 1 } },
      pending: { ok: true, value: [] },
      manual: false,
    },
    {
      type: "loadSettled",
      history: { ok: false, error: "down" },
      pending: { ok: false, error: "queue down" },
      manual: false,
    },
  ]);
  assert.equal(s.list.items.length, 1);
  assert.deepEqual(s.errors, { history: "down", pending: "queue down" });
  assert.equal(s.revision, 0);
});

test("filterChanged returns to page 1, drops rows and shows the skeleton again", () => {
  const s = reduce([
    {
      type: "loadSettled",
      history: { ok: false, error: "down" },
      pending: { ok: true, value: [] },
      manual: false,
    },
    { type: "list/loaded", items: [row(1)], total: 30 },
    { type: "list/loadFinished" },
    { type: "pagination/pageChanged", page: 2 },
    { type: "filterChanged", filter: { status: "denied" } },
  ]);
  assert.deepEqual(s.filter, { status: "denied" });
  assert.equal(s.pagination.page, 1);
  assert.equal(s.list.items.length, 0);
  assert.equal(s.list.total, 0);
  assert.equal(s.list.loaded, false);
  assert.equal(s.errors.history, "");
});

test("decided marks the history row and drops it from the queue", () => {
  const s = reduce([
    { type: "list/loaded", items: [row(1), row(2)], total: 2 },
    {
      type: "loadSettled",
      history: { ok: true, value: { items: [row(1), row(2)], total: 2 } },
      pending: { ok: true, value: [row(1), row(3)] },
      manual: false,
    },
    { type: "decided", id: 1, decision: "allowed", at: "2026-01-01T00:00:00Z" },
  ]);
  assert.equal(s.list.items[0].status, "allowed");
  assert.equal(s.list.items[0].decided_by, "human");
  assert.equal(s.list.items[0].decided_at, "2026-01-01T00:00:00Z");
  assert.equal(s.list.items[1].status, "pending");
  assert.deepEqual(
    s.pendingRows.map((r) => r.id),
    [3],
  );
  assert.equal(s.revision, 1);
});

test("batchDecided keeps only failed ids selected and lists their errors", () => {
  const s = reduce([
    { type: "selection/toggled", id: 1 },
    { type: "selection/toggled", id: 2 },
    { type: "batchChanged", patch: { decision: "denied" } },
    { type: "batchDecided", failed: [{ id: 2, error: "nope" }] },
  ]);
  assert.deepEqual([...s.selection], [2]);
  assert.deepEqual(s.batch.errors, [{ id: 2, error: "nope" }]);
  assert.equal(s.batch.decision, "denied");
  assert.equal(s.revision, 1);
});

test("an unchanged poll keeps the same state; a changed row or a manual reload does not", () => {
  const settled = (items, pending, manual = false) => ({
    type: "loadSettled",
    history: { ok: true, value: { items, total: items.length } },
    pending: { ok: true, value: pending },
    manual,
  });
  const s = reduce([settled([row(1), row(2)], [{ id: 2 }]), { type: "list/loadFinished" }]);
  assert.equal(reduce([settled([row(1), row(2)], [{ id: 2 }])], s), s);
  const changed = reduce([settled([row(1), row(2, { status: "allowed" })], [])], s);
  assert.equal(changed.list.items[1].status, "allowed");
  assert.deepEqual(changed.pendingRows, []);
  assert.equal(reduce([settled([row(1), row(2)], [{ id: 2 }], true)], s).revision, s.revision + 1);
});

test("a historical Turbo decision retains its audit actor and does not appear as pending", () => {
  const settled = (items, pending) => ({
    type: "loadSettled",
    history: { ok: true, value: { items, total: items.length } },
    pending: { ok: true, value: pending },
    manual: false,
  });
  const s = reduce([settled([row(1)], [row(1)]), { type: "list/loadFinished" }]);
  const next = reduce([settled([row(1, { status: "allowed", decided_by: "turbo" })], [])], s);
  assert.notEqual(next, s);
  assert.equal(next.list.items[0].decided_by, "turbo");
  assert.deepEqual(next.pendingRows, []);
});

test("late optimistic decisions preserve historical Turbo and settled operator records", () => {
  const historical = row(1, {
    status: "allowed",
    decided_by: "turbo",
    decided_at: "2020-01-01T00:00:00Z",
  });
  const manual = row(2, { status: "denied", decided_by: "human", decided_at: "2021-01-01T00:00:00Z" });
  const items = [historical, manual];
  const next = reduce([
    { type: "list/loaded", items, total: items.length },
    { type: "decided", id: 1, decision: "denied", at: "2026-01-01T00:00:00Z" },
    { type: "decided", id: 2, decision: "allowed", at: "2026-01-01T00:00:00Z" },
  ]);
  assert.deepEqual(next.list.items, items);
});

test("filterChanged accepts the human actor filter", () => {
  const s = reduce([{ type: "filterChanged", filter: { decided_by: "human" } }]);
  assert.deepEqual(s.filter, { decided_by: "human" });
  assert.equal(s.pagination.page, 1);
});

test("approval history marks the old Turbo result read-only and leaves operator decisions distinct", async (t) => {
  const historical = row(1, { status: "allowed", decided_by: "turbo" });
  const manual = row(2, { status: "allowed", decided_by: "human" });
  const pending = row(3);
  const items = [historical, manual, pending];
  t.mock.method(api, "interceptHistoryPage", async () => ({ items, total: items.length }));
  // A stale queue response must not make a historical row actionable.
  t.mock.method(api, "interceptPending", async () => [row(historical.id), pending]);
  const detail = t.mock.method(api, "interceptDetail", async (id) => ({
    ...items.find((item) => item.id === id),
    audit:
      id === historical.id
        ? {
            correlation: "exact",
            initial_action: "ask",
            initial_reason: "Historical reason",
            effective_action: "allow",
            execution_status: "awaiting_result",
          }
        : null,
  }));
  const approvalLookup = Promise.withResolvers();
  t.mock.method(api, "interceptGetOne", () => approvalLookup.promise);
  const decide = t.mock.method(api, "interceptDecide", async () => ({ ok: true }));
  t.mock.timers.enable({ apis: ["setTimeout"] });

  const { window } = new JSDOM("<div id='root'></div>", { url: "https://app.test", pretendToBeVisual: true });
  window.matchMedia = () => ({
    matches: true,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  });
  const globals = {
    window,
    document: window.document,
    getComputedStyle: window.getComputedStyle.bind(window),
    requestAnimationFrame: window.requestAnimationFrame.bind(window),
    cancelAnimationFrame: window.cancelAnimationFrame.bind(window),
    IS_REACT_ACT_ENVIRONMENT: true,
  };
  const existing = Object.keys(globals).map((name) => [name, Object.getOwnPropertyDescriptor(globalThis, name)]);
  for (const [name, value] of Object.entries(globals)) {
    Object.defineProperty(globalThis, name, { value, writable: true, configurable: true });
  }
  const { createRoot } = await import("react-dom/client");
  const { document } = window;
  const root = createRoot(document.querySelector("#root"));
  t.after(async () => {
    await act(() => root.unmount());
    window.close();
    for (const [name, descriptor] of existing) {
      if (descriptor) Object.defineProperty(globalThis, name, descriptor);
      else Reflect.deleteProperty(globalThis, name);
    }
  });

  await act(() => root.render(createElement(ApprovalRecords)));
  const history = document.querySelector('table[aria-label="Approval record list"]');
  assert.ok(history);
  assert.deepEqual(
    Array.from(document.querySelectorAll('[aria-label^="Select approval #"]'), (el) => el.getAttribute("aria-label")),
    ["Select approval #3"],
  );
  const [historyRow, manualRow, pendingRow] = history.querySelectorAll("tbody > tr");
  assert.match(historyRow.textContent, /History · Read-only.*Allowed.*Turbo/);
  assert.match(manualRow.textContent, /Allowed.*Human/);
  assert.doesNotMatch(manualRow.textContent, /History · Read-only/);
  assert.match(pendingRow.textContent, /Pending approval/);

  await act(async () => historyRow.querySelector('button[aria-label="Expand approval #1"]').click());
  const panel = document.querySelector('section[aria-label="Approval details #1"]');
  assert.ok(panel);
  assert.match(panel.textContent, /History · Read-only.*Allowed/);
  assert.match(panel.textContent, /Execution result unknown/);
  assert.doesNotMatch(panel.textContent, /awaiting execution result/i);
  assert.equal(
    Array.from(panel.querySelectorAll("button")).some((button) => /^(Allow|Deny)$/.test(button.textContent.trim())),
    false,
  );
  await act(async () => t.mock.timers.tick(5000));
  assert.equal(detail.mock.callCount(), 1, "an old awaiting_result marker does not poll for new results");
  assert.equal(decide.mock.callCount(), 0);

  await act(async () => pendingRow.querySelector('button[aria-label="Expand approval #3"]').click());
  const pendingPanel = document.querySelector('section[aria-label="Approval details #3"]');
  assert.equal(
    Array.from(pendingPanel.querySelectorAll("button")).some((button) => button.textContent.trim() === "Allow"),
    true,
  );
  await act(async () => {
    root.render(
      createElement(Transcript, {
        activity: [
          { seq: 1, worker: "mainagent", kind: "intercept_request", summary: "tool Bash requests approval (#1)" },
        ],
        fetchDetail: async () => "{}",
      }),
    );
  });
  const transcript = document.querySelector("#root");
  assert.deepEqual(
    Array.from(transcript.querySelectorAll("button"), (button) => button.textContent.trim()),
    ["Expand approval details"],
    "the transcript summary alone never enables a decision",
  );
  await act(async () => approvalLookup.resolve(historical));
  assert.match(transcript.textContent, /History · Read-only.*Allowed/);
  assert.deepEqual(
    Array.from(transcript.querySelectorAll("button"), (button) => button.textContent.trim()),
    ["Expand approval details"],
  );
});
