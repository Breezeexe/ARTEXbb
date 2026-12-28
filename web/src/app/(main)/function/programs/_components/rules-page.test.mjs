import { policyApi } from "@/lib/program-policy";

import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { test } from "node:test";

const url = "https://publisher.invalid/rules";
const source = "Read the catalogue.\nUnclear language?";
const proposal = {
  source_document: source,
  rules_review: {
    company_id: 0,
    base_policy_version_id: 0,
    source_sha256: createHash("sha256").update(source).digest("hex"),
    items: [
      { line: 1, kind: "scope", text: "Read the catalogue.", rejected: false },
      { line: 2, kind: "clarification", text: "Unclear language?", rejected: false },
    ],
  },
  ambiguities: [{ line: 2, code: "unclear" }],
};

test("a link goes only to the agent; creation sends the edited review and source, never its instructions", async (t) => {
  const calls = [];
  t.mock.method(globalThis, "fetch", async (path, init) => {
    calls.push([path, init.method, JSON.parse(init.body)]);
    if (path === "/api/programs/rules-review") return Response.json({ ...proposal, status: "approved", url });
    return Response.json({
      company_id: 3,
      policy_version_id: 2,
      revision: 1,
      version_label: "",
      source_type: "agent",
      status: "draft",
      created_by: "user:1",
      created_at: "2026-01-02T00:00:00Z",
      content_sha256: "a".repeat(64),
      decisions: [],
    });
  });
  const result = await policyApi.reviewPage(null, url);
  assert.deepEqual(result, proposal);
  result.rules_review.items[0].text = "Operator edit";
  const created = await policyApi.createProgram({
    name: "Program",
    source_document: source,
    review: result.rules_review,
  });
  assert.equal(created.status, "draft");
  assert.deepEqual(calls, [
    ["/api/programs/rules-review", "POST", { url }],
    [
      "/api/programs",
      "POST",
      { name: "Program", source_document: source, normalized_policy: { rules_review: result.rules_review } },
    ],
  ]);
});

test("reject invented quotes, mismatched owners and links with credentials", async (t) => {
  const requests = [];
  t.mock.method(globalThis, "fetch", async (path) => {
    requests.push(path);
    return Response.json({
      ...proposal,
      rules_review: {
        ...proposal.rules_review,
        company_id: 8,
        items: [{ ...proposal.rules_review.items[0], text: "Not in the document" }],
      },
    });
  });
  await assert.rejects(policyApi.reviewPage(8, url));
  await assert.rejects(policyApi.reviewPage(6, url));
  await assert.rejects(policyApi.reviewPage(6, "https://user:password@publisher.invalid/"));
  await assert.rejects(policyApi.reviewPage(6, "https://publisher.invalid/rules?key=private"));
  assert.deepEqual(requests, [
    "/api/companies/8/policy-versions/rules-review",
    "/api/companies/6/policy-versions/rules-review",
  ]);
});
