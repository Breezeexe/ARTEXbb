import { createElement } from "react";

import { renderToStaticMarkup } from "react-dom/server";

import { currentApprovedRevision, programTaskBinding } from "@/lib/task-program-policy.ts";

import { ProgramPolicyPreview } from "./task-program-policy.tsx";
import assert from "node:assert/strict";
import { test } from "node:test";

test("explicit program and approved revision produce a bound prepared task, not legacy grants", () => {
  assert.deepEqual(programTaskBinding(7, 11), { companyId: 7, policyVersionId: 11, companyIds: [], targetGate: true });
  for (const pair of [
    [undefined, 11],
    [7, undefined],
    [0, 11],
    [7, -1],
  ])
    assert.throws(() => programTaskBinding(...pair));
});
test("a revoked newest decision never reveals an older approval; drafts do not displace approval", () => {
  const approved = { policy_version_id: 11, revision: 1, status: "approved" };
  assert.equal(currentApprovedRevision([approved, { policy_version_id: 12, revision: 2, status: "draft" }]), 11);
  assert.equal(
    currentApprovedRevision([approved, { policy_version_id: 12, revision: 2, status: "revoked" }]),
    undefined,
  );
});
test("preflight shows real policy scope and a separate restrictions document without running anything", () => {
  const policy = {
    company_id: 7,
    policy_version_id: 11,
    revision: 3,
    status: "approved",
    current: true,
    scope: [
      { kind: "wildcard", value: "example.com" },
      { kind: "cidr", value: "8.8.8.0/24" },
    ],
    exclusions: [{ kind: "exact_host", value: "blocked.example.com" }],
    source_document: "No denial of service",
    enforcement: "Network scope enforced; textual restrictions are context only",
  };
  const html = renderToStaticMarkup(createElement(ProgramPolicyPreview, { policy }));
  assert.match(html, /\*\.example.com/);
  assert.match(html, /8\.8\.8\.0\/24/);
  assert.match(html, /blocked\.example.com/);
  assert.match(html, /No denial of service/);
  assert.match(html, /context only/);
  assert.doesNotMatch(html, /No asset scope configured/);
  const revoked = renderToStaticMarkup(
    createElement(ProgramPolicyPreview, { policy: { ...policy, current: false, status: "revoked" } }),
  );
  assert.match(revoked, /role="alert"/);
});

test("create, reopen and preflight use the explicit policy pair, never inventory or a write on read", async (t) => {
  const { api } = await import("@/lib/api");
  const calls = [];
  t.mock.method(globalThis, "fetch", async (path, init) => {
    calls.push({ path, method: init?.method ?? "GET", body: init?.body && JSON.parse(init.body), cache: init?.cache });
    return Response.json({ id: "19", company_id: 7, policy_version_id: 11, paused: true });
  });
  const task = await api.createTask({ description: "fixture", goal: "fixture", ...programTaskBinding(7, 11) });
  assert.equal(task.paused, true);
  assert.equal(calls[0].body.company_id, 7);
  assert.equal(calls[0].body.policy_version_id, 11);
  assert.deepEqual(calls[0].body.company_ids, []);
  assert.equal(calls[0].body.target_gate, true);
  await api.taskProgramPolicy(task.id);
  await api.programPolicyScope(7, 11);
  assert.deepEqual(
    calls.slice(1).map(({ path, method, cache }) => ({ path, method, cache })),
    [
      { path: "/api/tasks/19/program-policy", method: "GET", cache: "no-store" },
      { path: "/api/companies/7/policy-versions/11/execution-scope", method: "GET", cache: "no-store" },
    ],
  );
  assert.equal(calls.filter((call) => call.method !== "GET").length, 1);
});

test("switching programs discards old policy previews, and a failed revision never becomes ready", async (t) => {
  const { JSDOM } = await import("jsdom");
  const { act } = await import("react");
  const { createRoot } = await import("react-dom/client");
  const { ProgramTaskPicker } = await import("./task-program-policy.tsx");
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/function/tasks" });
  const previousWindow = globalThis.window;
  const previousDocument = globalThis.document;
  const previousAct = globalThis.IS_REACT_ACT_ENVIRONMENT;
  globalThis.window = dom.window;
  globalThis.document = dom.window.document;
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
  const root = createRoot(document.getElementById("root"));
  const ready = [];
  const changes = [];
  const onReady = (value) => ready.push(value);
  const onChange = (...pair) => changes.push(pair);
  const companies = [
    { id: 7, name: "Empty inventory", scope: [], asset_count: 0 },
    { id: 8, name: "Second program", scope: [] },
  ];
  const metadata = (company, id) => ({
    company_id: company,
    policy_version_id: id,
    revision: 1,
    version_label: "",
    source_type: "manual",
    status: "approved",
    created_by: "fixture",
    created_at: "2026-01-02T00:00:00Z",
    content_sha256: "a".repeat(64),
    decisions: [{ status: "approved", actor_id: 1, reason: "fixture", decided_at: "2026-01-02T00:00:01Z" }],
  });
  const policy = (company, id, host) => ({
    company_id: company,
    policy_version_id: id,
    current: true,
    revision: 1,
    scope: [{ kind: "exact_host", value: host }],
    exclusions: [],
    source_document: "Original restrictions",
    enforcement: "Network scope enforced; text is context only",
  });
  let releaseOld;
  let oldSignal;
  t.mock.method(globalThis, "fetch", async (path, init) => {
    if (path.endsWith("/policy-versions"))
      return Response.json([metadata(path.includes("/7/") ? 7 : 8, path.includes("/7/") ? 11 : 12)]);
    if (path.includes("/11/")) {
      oldSignal = init.signal;
      return new Promise((resolve) => {
        releaseOld = resolve;
      });
    }
    if (path.includes("/12/")) return Response.json(policy(8, 12, "new.example.org"));
    return Response.json({ error: "inactive" }, { status: 409 });
  });
  const render = (companyId, policyVersionId) =>
    act(async () => {
      root.render(createElement(ProgramTaskPicker, { companies, companyId, policyVersionId, onReady, onChange }));
    });
  try {
    await render(7, 11);
    assert.equal(document.getElementById("task-program").value, "7");
    assert.doesNotMatch(document.body.textContent, /No asset scope configured/);
    await render(8, 12);
    assert.equal(oldSignal.aborted, true);
    assert.match(document.body.textContent, /new.example.org/);
    assert.equal(ready.at(-1), true);
    await act(async () => {
      releaseOld(Response.json(policy(7, 11, "old.example.com")));
    });
    assert.doesNotMatch(document.body.textContent, /old.example.com/);
    await act(async () => {
      const select = document.getElementById("task-program");
      select.value = "7";
      select.dispatchEvent(new window.Event("change", { bubbles: true }));
    });
    assert.deepEqual(changes.at(-1), [7, undefined]);
    assert.equal(ready.at(-1), false);
    await render(8, 99);
    assert.equal(ready.at(-1), false);
    assert.ok(document.querySelector('[role="alert"]'));
    assert.doesNotMatch(document.body.textContent, /new.example.org/);
  } finally {
    await act(async () => {
      root.unmount();
    });
    dom.window.close();
    globalThis.window = previousWindow;
    globalThis.document = previousDocument;
    globalThis.IS_REACT_ACT_ENVIRONMENT = previousAct;
  }
});
