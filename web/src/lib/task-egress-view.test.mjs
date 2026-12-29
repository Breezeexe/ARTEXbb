import {
  egressEntryKey,
  egressRecentLimit,
  newestFirstEgressEntries,
  olderEgressEntriesHidden,
} from "@/lib/task-egress-view";
import { act, createElement, useLayoutEffect } from "react";

import { JSDOM } from "jsdom";

import assert from "node:assert/strict";
import test from "node:test";

// One audit-tail entry as the server returns it (api.TaskEgressEntry shape).
function entry(overrides = {}) {
  return {
    task_id: "7",
    ts: "2026-12-06T01:39:43Z",
    host: "h.example",
    port: 443,
    resolved_ip: "1.2.3.4",
    protocol: "https-connect",
    decision: "allow",
    bytes: 10,
    ...overrides,
  };
}

test("newest first regardless of the stored order, capped at the card limit", () => {
  const entries = [
    entry({ ts: "2026-12-06T01:39:41Z", host: "old.example" }),
    entry({ ts: "2026-12-06T01:39:43Z", host: "new.example" }),
    entry({ ts: "2026-12-06T01:39:42Z", host: "mid.example" }),
  ];
  const recent = newestFirstEgressEntries(entries, egressRecentLimit);
  assert.deepEqual(
    recent.map((e) => e.host),
    ["new.example", "mid.example", "old.example"],
  );
  // The cap keeps the newest limit entries; the input slice is not mutated.
  assert.equal(entries.length, 3);
  const many = Array.from({ length: egressRecentLimit + 5 }, (_, i) =>
    entry({ ts: `2026-12-06T01:39:${String(i).padStart(2, "0")}Z`, host: `h${i}.example` }),
  );
  const capped = newestFirstEgressEntries(many, egressRecentLimit);
  assert.equal(capped.length, egressRecentLimit);
  assert.equal(capped[0].host, `h${egressRecentLimit + 4}.example`);
});

test("the older-entries notice fires when the card cap hides entries (#1066)", () => {
  // 11 to 100 entries: entries_truncated is false (the backend only sets it
  // above 100 entries or 256 KiB), but the card shows 10 — the notice must
  // still appear instead of truncating silently.
  const entries = Array.from({ length: 11 }, (_, i) => entry({ host: `h${i}.example` }));
  const recent = newestFirstEgressEntries(entries, egressRecentLimit);
  assert.equal(recent.length, 10);
  assert.equal(olderEgressEntriesHidden(entries.length, recent.length, false), true);
});

test("the older-entries notice stays hidden when nothing is hidden", () => {
  const entries = Array.from({ length: egressRecentLimit }, (_, i) => entry({ host: `h${i}.example` }));
  const recent = newestFirstEgressEntries(entries, egressRecentLimit);
  assert.equal(olderEgressEntriesHidden(entries.length, recent.length, false), false);
  assert.equal(olderEgressEntriesHidden(0, 0, false), false);
});

test("backend truncation shows the notice even when the returned entries fit the cap", () => {
  assert.equal(olderEgressEntriesHidden(3, 3, true), true);
});

test("two identical hits in the same timestamp get distinct row keys (#1066)", () => {
  const a = entry();
  const b = entry();
  assert.deepEqual(a, b); // identical content and timestamp
  const keyA = egressEntryKey(0, a);
  const keyB = egressEntryKey(1, b);
  assert.notEqual(keyA, keyB);
  // Distinct entries keep distinct keys too.
  assert.notEqual(egressEntryKey(0, a), egressEntryKey(0, entry({ host: "other.example" })));
});

async function openEgressCard(t) {
  const { window } = new JSDOM("<div id='root'></div>", { url: "https://app.test", pretendToBeVisual: true });
  const requests = [];
  const globals = {
    window,
    document: window.document,
    HTMLElement: window.HTMLElement,
    MutationObserver: window.MutationObserver,
    IS_REACT_ACT_ENVIRONMENT: true,
    fetch(path, init) {
      const request = Promise.withResolvers();
      requests.push({ ...request, path, init });
      return request.promise;
    },
  };
  const previous = Object.entries(globals).map(([name, value]) => {
    const descriptor = Object.getOwnPropertyDescriptor(globalThis, name);
    Object.defineProperty(globalThis, name, { configurable: true, writable: true, value });
    return [name, descriptor];
  });
  const container = window.document.querySelector("#root");
  let root;
  t.after(async () => {
    if (root) await act(() => root.unmount());
    window.close();
    for (const [name, descriptor] of previous) {
      if (descriptor) Object.defineProperty(globalThis, name, descriptor);
      else Reflect.deleteProperty(globalThis, name);
    }
  });
  const { createRoot } = await import("react-dom/client");
  const { TaskEgressCard } = await import("@/app/(main)/function/tasks/detail/_tabs/overview-tab");
  root = createRoot(container);
  const committed = [];
  function Workspace({ taskId }) {
    useLayoutEffect(() => {
      // Observe the DOM after the route changes, before fetch effects run.
      committed.push(container.textContent);
    });
    return createElement(TaskEgressCard, { taskId });
  }
  return {
    committed,
    container,
    requests,
    open: (taskId) => act(() => root.render(createElement(Workspace, { taskId }))),
    refresh: () => act(() => container.querySelector('button[aria-label="Refresh"]').click()),
    answer: (request, response) => act(async () => request.resolve(response)),
  };
}

function egressResponse(overrides = {}) {
  return Response.json({
    sandbox_mode: "required",
    domains: ["prior.example.test"],
    cidrs: [],
    allow_rule_count: 1,
    scope_error: "",
    audit_written: true,
    audit_size: 100,
    audit_mtime: "2026-12-06T01:39:43Z",
    entries: [entry({ host: "audit.example.test" })],
    entries_truncated: false,
    ...overrides,
  });
}

test("refreshing an egress card does not leave a stale permission confirmed on error", async (t) => {
  const { container, open, refresh, answer, requests } = await openEgressCard(t);
  await open("7");
  await answer(requests[0], egressResponse());
  assert.match(container.textContent, /prior\.example\.test/);
  assert.match(container.textContent, /Task allow rules also grant egress: 1/);
  await refresh();
  assert.doesNotMatch(container.textContent, /prior\.example\.test|Enforced allowlist|allowlist is empty/i);
  assert.match(container.textContent, /audit\.example\.test:443/);

  await answer(requests[1], Response.json({ error: "Policy storage unavailable" }, { status: 503 }));
  assert.match(container.textContent, /Policy storage unavailable/);
  assert.match(container.textContent, /audit\.example\.test:443/);
  assert.doesNotMatch(
    container.textContent,
    /prior\.example\.test|Task allow rules also grant egress|allowlist is empty/i,
  );
});

test("reopening an egress card requests fresh scope without showing another task's decision", async (t) => {
  const { committed, container, open, answer, requests } = await openEgressCard(t);
  await open("7");
  await answer(requests[0], egressResponse());
  assert.match(container.textContent, /prior\.example\.test/);
  await open("12");
  assert.doesNotMatch(committed.at(-1), /prior\.example\.test|audit\.example\.test:443/);
  await open("7");
  assert.doesNotMatch(committed.at(-1), /prior\.example\.test|audit\.example\.test:443/);

  assert.deepEqual(
    requests.map(({ path, init }) => [path, init.cache]),
    [
      ["/api/tasks/7/egress", "no-store"],
      ["/api/tasks/12/egress", "no-store"],
      ["/api/tasks/7/egress", "no-store"],
    ],
  );
  await answer(
    requests[2],
    egressResponse({
      domains: [],
      allow_rule_count: 0,
      scope_error: "The task scope could not be read; see the server log.",
    }),
  );
  // An old request can still return even when the browser no longer owns it.
  await answer(requests[1], egressResponse({ domains: ["another.example.test"] }));
  assert.doesNotMatch(container.textContent, /another\.example\.test|Enforced allowlist|allowlist is empty/i);
  assert.match(container.textContent, /scope could not be read/);
  assert.match(container.textContent, /audit\.example\.test:443/);
});
