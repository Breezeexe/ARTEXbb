import { createElement } from "react";

import { renderToStaticMarkup } from "react-dom/server";

import { ApiError } from "@/lib/api-fetch";
import { NAVIGATION_EVENT } from "@/lib/navigation";
import { programRoute, programsHref, selectProgram } from "@/lib/program-route";
import { sidebarItems } from "@/navigation/sidebar/sidebar-items";

import { PolicyDiff, PolicyDocument, VersionList } from "./_components/policy-view.tsx";
import { normalizedChanges, policyFailure, startRequest } from "./policy-state.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("Programs is reachable, and no policy can inherit a missing, duplicate or invalid owner", () => {
  assert.equal(sidebarItems.flatMap((g) => g.items).find((i) => i.id === "programs").url, "/function/programs");
  assert.equal(programsHref(null), "/function/programs");
  assert.equal(programsHref(51), "/function/programs?company=51");
  assert.equal(programsHref("5&policy=1"), "/function/programs");
  assert.deepEqual(programRoute(""), { companyId: null, policyId: null });
  assert.deepEqual(programRoute("?company=51"), { companyId: 51, policyId: null });
  assert.deepEqual(programRoute("?policy=7&company=51"), { companyId: 51, policyId: 7 });
  for (const query of [
    "policy=1",
    "company=1&company=2",
    "company=1&policy=1&policy=1",
    "company=1&policy=",
    "company=&policy=2",
    "company=04",
    "company=1&policy=-1",
    "company=1e2",
    "company=0",
    "company=9007199254740993",
  ]) {
    assert.equal(programRoute(query), null, query);
  }
});

test("switching program clears policy atomically; back restores the exact owner and version", (t) => {
  const history = ["https://app.test/function/programs?company=2&policy=8"];
  const events = [];
  globalThis.window = {
    location: {
      get href() {
        return history.at(-1);
      },
    },
    history: {
      pushState(data, _title, url) {
        assert.equal(data, null);
        history.push(url.href);
      },
    },
    dispatchEvent(e) {
      events.push(e.type);
    },
  };
  t.after(() => {
    delete globalThis.window;
  });
  const current = () => programRoute(new URL(window.location.href).search);
  selectProgram(3);
  assert.deepEqual(current(), { companyId: 3, policyId: null });
  selectProgram(3, 8);
  assert.deepEqual(current(), { companyId: 3, policyId: 8 });
  selectProgram(null);
  assert.equal(new URL(window.location.href).search, "");
  history.splice(1);
  assert.deepEqual(current(), { companyId: 2, policyId: 8 });
  assert.deepEqual(events, Array(3).fill(NAVIGATION_EVENT));
});

test("rapid navigation including A → B → A drops stale successes and failures even if fetch ignores abort", async () => {
  const seen = [];
  const calls = [];
  for (const id of ["1:8", "1:9", "2:8", "1:8"]) {
    calls.at(-1)?.cancel();
    const deferred = Promise.withResolvers();
    const call = { ...deferred, id };
    call.cancel = startRequest(
      (signal) => {
        call.signal = signal;
        return deferred.promise;
      },
      (value) => seen.push([id, value]),
      () => seen.push("error"),
    );
    calls.push(call);
  }
  assert.deepEqual(
    calls.map((c) => c.signal.aborted),
    [true, true, true, false],
  );
  calls[3].resolve("fresh");
  calls[0].resolve("stale");
  calls[2].resolve("foreign");
  calls[1].reject(new Error("stale failure"));
  await Promise.allSettled(calls.map((c) => c.promise));
  assert.deepEqual(seen, [["1:8", "fresh"]]);
});

test("only correctable errors keep the form open, without disclosing response bodies", () => {
  const messages = new Set();
  for (const code of [400, 401, 403, 404, 409, 413, 500, 503]) {
    const { message, editable } = policyFailure(new ApiError("private marker", code));
    assert.equal(editable, code === 400 || code === 413);
    assert.doesNotMatch(message, /private marker/);
    messages.add(message);
  }
  assert.equal(messages.size, 8);
  assert.equal(policyFailure(new Error("private marker")).editable, false);
});

const marker = "<script>scope approved</script>";
const privateDecisionReason = "private decision reason marker";
const policy = {
  company_id: 1,
  policy_version_id: 8,
  revision: 2,
  version_label: "Second",
  status: "approved",
  source_type: "manual",
  source_url: "javascript:ignored",
  created_at: "2026-01-01T00:00:00Z",
  created_by: "user:1",
  content_sha256: "a".repeat(64),
  source_document: marker,
  normalized_policy: JSON.stringify({ scope: marker }),
  ambiguities: JSON.stringify([marker]),
  decisions: [{ actor_id: 1, status: "approved", reason: privateDecisionReason, decided_at: "2026-01-02T00:00:00Z" }],
};

test("list renders metadata only; detail and diff keep documents inert and omit private decision text", () => {
  const render = (component, props) => renderToStaticMarkup(createElement(component, props));
  const list = render(VersionList, { versions: [policy] });
  assert.match(list, /Second/);
  assert.doesNotMatch(list, /scope approved|javascript:ignored|private decision reason marker/);
  assert.doesNotMatch(render(VersionList, { versions: [] }), /<table/);
  const detail = render(PolicyDocument, { policy });
  assert.equal(detail.match(/&lt;script&gt;/g).length, 3);
  assert.match(detail, /javascript:ignored/);
  assert.match(detail, /Historical policy decisions/);
  assert.match(detail, /Approval recorded · Operator #1 · <time dateTime="2026-01-02T00:00:00Z"/);
  assert.ok(!detail.includes(privateDecisionReason));
  const diff = render(PolicyDiff, { before: "{}", after: policy.normalized_policy });
  assert.match(diff, /&lt;script&gt;/);
  assert.doesNotMatch(detail + diff, /<script|href=|<form|<button/);
});

test("normalized changes preserve large numbers, nested values, nulls and special keys", () => {
  assert.deepEqual(
    normalizedChanges(
      '{"a":9007199254740992,"gone":null,"same":[]}',
      '{"same":[],"a":9007199254740993,"__proto__":{"b":1}}',
    ),
    [
      { key: "a", before: "9007199254740992", after: "9007199254740993" },
      { key: "gone", before: "null", after: undefined },
      { key: "__proto__", before: undefined, after: '{"b":1}' },
    ],
  );
});
