import { A, B, fixture, programs } from "../company-harness.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const collection = (company) => `/api/companies/${company.id}/policy-versions`;
const history = (company) => `${collection(company)}/access-history`;
const byText = (view, text) => view.find(({ props }) => props.children === text);
const pastApproval = {
  id: 8,
  company_id: A.id,
  policy_version_id: 23,
  revision: 3,
  decided_at: "2026-01-03T08:30:00Z",
  source: "operator",
  action: "policy",
  outcome: "allowed",
  reason: "rules_verified",
};

async function openRules(t) {
  const env = fixture(t, { defer: ({ path }) => path.includes("/policy-versions") });
  env.visit(`${programs}?company=${A.id}`);
  const page = env.programsPage({ renderPolicies: true });
  await env.reply(env.lastRequest(), [A, B]);
  await env.reply(env.lastRequest(collection(A)), []);
  return { env, page };
}

function expand(env, page) {
  const historyPanel = page.find((node) => node.type === "details" && node.props.onToggle);
  assert.ok(historyPanel, "Program Rules must include a collapsible access history panel");
  historyPanel.props.onToggle({ currentTarget: { open: true } });
  env.render();
}

test("the program lazily opens a historical decision without creating a current permission", async (t) => {
  const { env, page } = await openRules(t);
  assert.ok(byText(page, "No policy is currently in effect."));
  assert.ok(!env.calls.some(({ path }) => path.endsWith("/access-history")));
  expand(env, page);
  const read = env.lastRequest(history(A));
  assert.equal(read.method, "GET");
  await env.reply(read, { events: [pastApproval] });
  assert.ok(byText(page, "Program A"));
  assert.ok(byText(page, "Revision #3"));
  assert.ok(page.find(({ type, props }) => type === "time" && props.dateTime === pastApproval.decided_at));
  assert.ok(byText(page, "Operator"));
  assert.ok(byText(page, "Rules verified against the source"));
  assert.ok(byText(page, "Historical decisions do not grant current access."));
  assert.ok(byText(page, "No policy is currently in effect."));
  assert.ok(!env.calls.some(({ method }) => method === "POST"));
});

test("the program can retry and load older decisions using the server cursor", async (t) => {
  const { env, page } = await openRules(t);
  expand(env, page);
  const recent = {
    ...pastApproval,
    id: 2,
    decided_at: "2026-01-03T08:30:01Z",
    outcome: "revoked",
    reason: "rules_changed",
  };
  await env.reply(env.lastRequest(history(A)), { events: [recent], next_before: 2 });
  const button = byText(page, "Load older decisions");
  assert.ok(button, "a cursor exposes older records for the selected program");
  button.props.onClick();
  env.render();
  const older = `${history(A)}?before=2`;
  await env.reply(env.lastRequest(older), { error: "fixture-storage-error" }, 503);
  assert.ok(byText(page, "Program rules changed"), "a transient failure does not erase the loaded page");
  assert.ok(byText(page, "Access history could not be loaded."));
  byText(page, "Retry").props.onClick();
  env.render();
  await env.reply(env.lastRequest(older), { events: [pastApproval] });
  assert.ok(byText(page, "Program rules changed"));
  assert.ok(byText(page, "Rules verified against the source"));
  assert.ok(!byText(page, "Access history could not be loaded."));
  assert.ok(!byText(page, "Load older decisions"));
});

test("switching programs cancels the old read and rejects a mixed-owner response", async (t) => {
  const { env, page } = await openRules(t);
  expand(env, page);
  const old = env.lastRequest(history(A));

  env.visit(`${programs}?company=${B.id}`);
  assert.ok(old.signal.aborted);
  await env.reply(env.lastRequest(), [A, B]);
  await env.reply(env.lastRequest(collection(B)), []);
  assert.ok(!byText(page, "Historical decisions do not grant current access."));
  expand(env, page);
  await env.reply(old, { events: [pastApproval] });
  assert.ok(!byText(page, "Rules verified against the source"));

  const denied = {
    ...pastApproval,
    id: 3,
    company_id: B.id,
    decided_at: "2026-01-03T08:30:01Z",
    source: "target_gate",
    action: "target",
    outcome: "denied",
    reason: "rule_blocked",
    task_id: 7,
    request_id: 41,
    target_ref: "0123456789abcdef",
    audit: { approver: "private-token-marker" },
  };
  await env.reply(env.lastRequest(history(B)), { events: [denied, pastApproval] });
  assert.ok(byText(page, "Access history could not be loaded."));
  assert.ok(!byText(page, "Rules verified against the source"));
  assert.ok(!byText(page, "Blocked by an asset rule"));

  byText(page, "Retry").props.onClick();
  env.render();
  await env.reply(env.lastRequest(history(B)), { events: [{ ...denied, reason: "private-token-marker" }] });
  assert.ok(byText(page, "Access history could not be loaded."));
  assert.ok(!byText(page, "private-token-marker"));

  byText(page, "Retry").props.onClick();
  env.render();
  await env.reply(env.lastRequest(history(B)), { events: [denied] });
  assert.ok(byText(page, "Program B"));
  assert.ok(byText(page, "Task #7"));
  assert.ok(byText(page, "Request #41"));
  assert.ok(byText(page, "Target 0123456789abcdef"));
  assert.ok(byText(page, "Blocked by an asset rule"));
  assert.ok(!byText(page, "private-token-marker"));
  assert.ok(!byText(page, "Rules verified against the source"));
});

test("the former policy detail history does not display unclassified decision text", async (t) => {
  const env = fixture(t, { defer: ({ path }) => path.includes("/policy-versions") });
  env.visit(`${programs}?company=${A.id}&policy=23`);
  const page = env.programsPage({ renderPolicies: true });
  await env.reply(env.lastRequest(), [A, B]);
  const decision = {
    status: "approved",
    actor_id: 1,
    reason: "fixture-private-string-in-old-decision",
    decided_at: pastApproval.decided_at,
  };
  const version = {
    company_id: A.id,
    policy_version_id: 23,
    revision: 3,
    version_label: "",
    source_type: "manual",
    status: "approved",
    created_by: "user:1",
    created_at: "2026-01-03T08:20:00Z",
    content_sha256: "a".repeat(64),
    decisions: [decision],
  };
  await env.reply(env.lastRequest(collection(A)), [version]);
  await env.reply(env.lastRequest(`${collection(A)}/23`), {
    ...version,
    source_document: "rules for this policy",
    normalized_policy: {},
    ambiguities: [],
  });
  assert.ok(byText(page, "Historical policy decisions"));
  assert.ok(byText(page, "Current policy: revision #3"));
  assert.ok(!page.find(({ props }) => [props.children].flat().includes(decision.reason)));
});

test("access history explains standard reasons and policy vetoes without disclosing custom notes", async (t) => {
  const { env, page } = await openRules(t);
  expand(env, page);
  const preset = { ...pastApproval, reason: "scope_confirmed" };
  const denial = {
    ...pastApproval,
    id: 9,
    decided_at: "2026-01-03T08:30:01Z",
    source: "system",
    outcome: "denied",
    reason: "scope_conflict",
    task_id: 7,
  };
  const custom = {
    ...pastApproval,
    id: 10,
    decided_at: "2026-01-03T08:30:02Z",
    outcome: "revoked",
    reason: "policy_revoked",
    private_note: "fixture-private-string",
  };
  const detached = {
    ...denial,
    id: 11,
    decided_at: "2026-01-03T08:30:03Z",
    reason: "live_check_required",
  };
  await env.reply(env.lastRequest(history(A)), { events: [detached, custom, denial, preset] });
  assert.ok(byText(page, "Scope and exclusions confirmed"));
  assert.ok(byText(page, "Task #7"));
  assert.ok(byText(page, "Additional company grants conflicted with the task binding"));
  assert.ok(byText(page, "A live policy check was required"));
  assert.ok(byText(page, "Custom note hidden"));
  assert.ok(!byText(page, "fixture-private-string"));
  assert.ok(!byText(page, "Access history could not be loaded."));
});
