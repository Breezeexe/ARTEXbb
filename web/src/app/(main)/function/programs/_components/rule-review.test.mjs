import { createElement } from "react";

import { renderToStaticMarkup } from "react-dom/server";

import { policyApi } from "@/lib/program-policy";

import { DecisionDialog, DraftForm } from "./policy-forms.tsx";
import { PolicyDocument } from "./policy-view.tsx";
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { test } from "node:test";

const source = "Scope: First\r\nExcluded: First";
const review = {
  company_id: 7,
  base_policy_version_id: 3,
  source_sha256: createHash("sha256").update(source).digest("hex"),
  items: [
    { line: 1, kind: "scope", text: "First", rejected: false },
    { line: 2, kind: "exclusion", text: "First", rejected: false },
  ],
};
const ambiguities = [
  { line: 1, code: "conflict" },
  { line: 2, code: "conflict" },
];

test("a suggestion must match the program, source text and original lines", async (t) => {
  const calls = [];
  t.mock.method(globalThis, "fetch", async (path, init) => {
    calls.push([path, init.method, JSON.parse(init.body)]);
    return Response.json({ rules_review: review, ambiguities, status: "approved" });
  });
  assert.deepEqual(await policyApi.parse(7, source), { rules_review: review, ambiguities });
  assert.deepEqual(calls, [["/api/companies/7/policy-versions/parse", "POST", { source_document: source }]]);
  await assert.rejects(policyApi.parse(8, source));
  await assert.rejects(policyApi.parse(7, `${source} `));
});

test("a proposal canceled while its source is being checked is not delivered", async (t) => {
  const controller = new AbortController();
  t.mock.method(globalThis, "fetch", async () => Response.json({ rules_review: review, ambiguities }));
  const digest = crypto.subtle.digest.bind(crypto.subtle);
  t.mock.method(crypto.subtle, "digest", async (...args) => {
    const result = await digest(...args);
    controller.abort();
    return result;
  });
  await assert.rejects(policyApi.parse(7, source, controller.signal), { name: "AbortError" });
});

test("reopening a disputed draft displays the original and prevents an approval dialog until corrected", () => {
  const policy = {
    company_id: 7,
    policy_version_id: 4,
    revision: 2,
    source_document: source,
    source_type: "manual",
    normalized_policy: JSON.stringify({ rules_review: review }),
    ambiguities: JSON.stringify(ambiguities),
    status: "draft",
    created_at: "2026-01-02T00:00:00Z",
    created_by: "user:1",
    decisions: [],
    proposal: { rules_review: review, ambiguities },
  };
  const display = renderToStaticMarkup(createElement(PolicyDocument, { policy }));
  assert.match(display, /Conflicting rules/);
  assert.match(display, /Program scope/);
  assert.match(display, /<blockquote[^>]*>Excluded: First<\/blockquote>/);
  assert.doesNotMatch(display, /source_sha256/);
  const edit = renderToStaticMarkup(createElement(DraftForm, { companyId: 7, initial: policy, busy: false }));
  assert.match(edit, /Parse rules/);
  assert.match(edit, /Reject item 1/);
  assert.doesNotMatch(edit, /JSON object/);
  const approval = renderToStaticMarkup(createElement(DecisionDialog, { policy, busy: false }));
  assert.doesNotMatch(approval, /Approve policy/);
  assert.match(approval, /Resolve/);
});
