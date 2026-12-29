import { getToken } from "@/lib/auth";

import { A, assertStored, B, browser, fixture, localStorage, programs } from "./company-harness.mjs";
import { policySession } from "./policy-state.ts";
import assert from "node:assert/strict";
import test from "node:test";

const collection = (company = 1) => `/api/companies/${company}/policy-versions`;
const detail = (company = 1, id = 7) => `${collection(company)}/${id}`;
const selectedRoute = (company = 1, id = 7) => `${programs}?company=${company}&policy=${id}`;
const actions = { draft: "Approve policy", approved: "Revoke policy", revoked: null };
const decisions = [
  { status: "approved", actor_id: 1, reason: "Operator reviewed", decided_at: "2026-01-03T00:00:00Z" },
  { status: "revoked", actor_id: 1, reason: "Operator reviewed", decided_at: "2026-01-04T00:00:00Z" },
];
const statuses = ["draft", "approved", "revoked"];

function version(status, company = 1, id = 7) {
  return {
    company_id: company,
    policy_version_id: id,
    revision: id,
    version_label: `revision-${id}`,
    source_type: "manual",
    source_url: "https://example.test/tos",
    status,
    created_by: "user:1",
    created_at: "2026-01-02T00:00:00Z",
    content_sha256: "a".repeat(64),
    decisions: decisions.slice(0, statuses.indexOf(status)),
  };
}

function document(metadata) {
  return { ...metadata, source_document: "rules for this policy", normalized_policy: {}, ambiguities: [] };
}

const writes = (env) => env.calls.filter(({ method }) => method === "POST");
const button = (page, label) =>
  page.find((node) => node.type === "Button" && (node.props.children === label || node.props["aria-label"] === label));
const available = (page) =>
  Object.values(actions).find((label) => {
    if (label === null) return false;
    const trigger = button(page, label);
    return trigger && !trigger.props.disabled;
  }) ?? null;
const errorText = (page) => page.find((node) => node.props.role === "alert")?.props.children;
const displayed = (page) => page.find((node) => node.type === "Badge")?.props.children?.toLowerCase();
const form = (page) => page.find((node) => node.type === "form");
const savedListStatus = (page) =>
  page.find((node) => Array.isArray(node.props.versions))?.props.versions.find((row) => row.policy_version_id === 7)
    ?.status;

function submit(page) {
  const onSubmit = form(page)?.props.onSubmit;
  assert.ok(onSubmit, "the rendered production PolicyDecision form must be open");
  const event = { currentTarget: { get: () => "Operator reviewed" }, preventDefault: () => undefined };
  return () => onSubmit(event);
}

function reload(env, page) {
  const trigger = page.find(
    (node) =>
      node.type === "Button" &&
      (node.props.children === "Reload" || node.props["aria-label"] === "Reload") &&
      !node.props.disabled,
  );
  assert.ok(trigger, "the UI must offer a manual Reload");
  trigger.props.onClick();
  env.render();
}

function pendingPair(env, company = 1, id = 7) {
  return { list: env.lastRequest(collection(company)), detail: env.lastRequest(detail(company, id)) };
}

async function replyPair(env, pair, listVersion, detailVersion, order, checkInterim = () => undefined) {
  const item = listVersion?.policy_version_id ?? 7;
  const company = listVersion?.company_id ?? 1;
  const other = version("draft", company, item + 10);
  const responses = {
    list: () =>
      listVersion === "fail"
        ? env.reply(pair.list, { error: "List unavailable" }, 503)
        : env.reply(pair.list, listVersion ? [listVersion, other] : [other]),
    detail: () =>
      detailVersion === "fail"
        ? env.reply(pair.detail, { error: "Detail unavailable" }, 503)
        : env.reply(pair.detail, document(detailVersion)),
  };
  await responses[order]();
  checkInterim();
  await responses[order === "list" ? "detail" : "list"]();
}

async function setup(t, status) {
  // The host substitutes the browser's construction from an HTML form; the
  // production PolicyDecision component still reads and validates the reason.
  t.mock.method(globalThis, "FormData", function fromTestForm(formData) {
    return formData;
  });
  const env = fixture(t, { defer: (call) => call.path.includes("/policy-versions") });
  env.visit(selectedRoute());
  const page = env.programsPage({ renderPolicies: true });
  await env.reply(env.lastRequest(), [A, B]);
  const model = version(status);
  await replyPair(env, pendingPair(env), model, model, "list");
  assert.equal(available(page), actions[status]);
  assert.equal(displayed(page), status);
  assert.equal(savedListStatus(page), status);
  return { env, page, model };
}

async function mutate(env, page, before, after) {
  const trigger = button(page, actions[before]);
  assert.ok(trigger && !trigger.props.disabled);
  assert.equal(form(page), undefined, "a closed dialog cannot submit");
  const dialog = page.find((node) => node.type === "Dialog");
  dialog.props.onOpenChange(true);
  env.render();
  const confirm = page.find((node) => node.type === "Button" && node.props.type === "submit");
  assert.ok(confirm && !confirm.props.disabled);
  assert.equal(confirm.props.children, before === "draft" ? "Confirm approval" : "Confirm revocation");

  const staleSubmit = submit(page);
  staleSubmit();
  staleSubmit();
  env.render();
  const posts = writes(env);
  assert.equal(posts.length, 1, "double submit must send exactly one POST");
  const [post] = posts;
  assert.equal(post.path, `${detail()}/${before === "draft" ? "approve" : "revoke"}`);
  assert.deepEqual(JSON.parse(post.body), { expected_status: before, reason: "Operator reviewed" });
  assert.equal(available(page), null);
  const next = version(after);
  await env.reply(post, next);
  return { next, staleSubmit, pair: pendingPair(env) };
}

for (const order of ["list", "detail"]) {
  for (const [before, after] of [
    ["draft", "approved"],
    ["approved", "revoked"],
  ]) {
    for (const [label, choose, consistent] of [
      ["fresh List / stale Detail", (old, next) => [next, old], false],
      ["stale List / fresh Detail", (old, next) => [old, next], false],
      ["both reads below the mutation floor", (old) => [old, old], false],
      ["both reads confirm the transition", (_, next) => [next, next], true],
      ["selected version missing", (_, next) => [null, next], false],
      ["immutable label mismatch", (_, next) => [{ ...next, version_label: "mismatch" }, next], false],
      ["selected version belongs to a different company", (_, next) => [{ ...next, company_id: 2 }, next], false],
      [
        "decision history mismatch",
        (_, next) => [
          { ...next, decisions: next.decisions.map((row) => ({ ...row, reason: "Changed after decision" })) },
          next,
        ],
        false,
      ],
      ["List successful / Detail failed", (_, next) => [next, "fail"], false],
      ["List failed / Detail successful", (_, next) => ["fail", next], false],
      ["both reads failed", () => ["fail", "fail"], false],
    ]) {
      test(`${before} → ${after}: ${label} (${order} first)`, async (t) => {
        const { env, page, model } = await setup(t, before);
        const { next, staleSubmit, pair } = await mutate(env, page, before, after);
        const [listed, selected] = choose(model, next);
        await replyPair(env, pair, listed, selected, order, () => {
          assert.equal(available(page), null, "one GET cannot release the decision lock");
        });
        if (!consistent) {
          assert.equal(available(page), null, "a conflicting or failed read cannot publish a decision");
          staleSubmit();
          assert.equal(writes(env).length, 1, "stale dialog cannot submit while a reload is rejected");
          assert.ok(errorText(page), "show a reload/consistency error");
          if (listed !== "fail" && selected !== "fail") {
            assert.equal(displayed(page), after, "show the mutation status, not a stale GET");
            assert.ok(savedListStatus(page) === undefined || savedListStatus(page) === after);
          }
          reload(env, page);
          await replyPair(env, pendingPair(env), next, next, order);
        }
        assert.equal(errorText(page), undefined);
        assert.equal(displayed(page), after);
        assert.equal(savedListStatus(page), after);
        assert.equal(available(page), actions[after]);

        staleSubmit();
        assert.equal(writes(env).length, 1, "stale dialog cannot submit after recovery");
      });
    }
  }
}

for (const order of ["list", "detail"]) {
  test(`approve accepts a consistent later revoked snapshot (${order} first)`, async (t) => {
    const { env, page } = await setup(t, "draft");
    const { pair, staleSubmit } = await mutate(env, page, "draft", "approved");
    const later = version("revoked");
    await replyPair(env, pair, later, later, order, () => assert.equal(available(page), null));
    assert.equal(errorText(page), undefined);
    assert.equal(displayed(page), "revoked");
    assert.equal(savedListStatus(page), "revoked");
    assert.equal(available(page), null);
    staleSubmit();
    assert.equal(writes(env).length, 1);
  });

  for (const [before, after] of [
    ["draft", "approved"],
    ["approved", "revoked"],
  ]) {
    test(`manual Reload rejects a torn ${before}/${after} read before any POST (${order} first)`, async (t) => {
      const { env, page, model } = await setup(t, before);
      const next = version(after);
      reload(env, page);
      const [listed, selected] = order === "list" ? [next, model] : [model, next];
      await replyPair(env, pendingPair(env), listed, selected, order, () => assert.equal(available(page), null));
      assert.equal(available(page), null);
      assert.match(errorText(page), /reload/i);
      assert.equal(displayed(page), before);
      assert.ok(savedListStatus(page) === undefined || savedListStatus(page) === before);
      assert.equal(writes(env).length, 0);

      reload(env, page);
      await replyPair(env, pendingPair(env), next, next, order);
      assert.equal(errorText(page), undefined);
      assert.equal(displayed(page), after);
      assert.equal(savedListStatus(page), after);
      assert.equal(available(page), actions[after]);
      assert.equal(writes(env).length, 0);
    });

    for (const [label, navigate, company, policy] of [
      ["policy selection changes", (env) => env.visit(selectedRoute(1, 8)), 1, 8],
      ["company changes", (env) => env.visit(selectedRoute(2, 7)), 2, 7],
      ["unmount", (_, page) => page.unmount(), null, null],
    ]) {
      test(`${after} verification is discarded when ${label} (${order} first)`, async (t) => {
        const { env, page, model } = await setup(t, before);
        const { pair, staleSubmit } = await mutate(env, page, before, after);
        navigate(env, page);
        assert.equal(pair.list.signal.aborted, true);
        assert.equal(pair.detail.signal.aborted, true);
        if (company !== null) {
          if (company !== 1) await env.reply(env.lastRequest(), [A, B]);
          const newVersion = version("draft", company, policy);
          await replyPair(env, pendingPair(env, company, policy), newVersion, newVersion, order);
        }
        await replyPair(env, pair, model, model, order);
        staleSubmit();
        assert.equal(writes(env).length, 1, "an old event cannot mutate either selection");
        if (company !== null) {
          assert.equal(available(page), "Approve policy", "mutation floor must not leak between versions or companies");
          assert.equal(errorText(page), undefined);
          assert.equal(displayed(page), "draft");
        }
      });
    }
  }
}

test("a successful reload cannot erase the mutation floor for later manual refreshes", async (t) => {
  const { env, page, model } = await setup(t, "draft");
  const { pair, next, staleSubmit } = await mutate(env, page, "draft", "approved");
  await replyPair(env, pair, next, next, "list");
  reload(env, page);
  await replyPair(env, pendingPair(env), model, model, "detail");
  assert.match(errorText(page), /reload/i);
  assert.equal(displayed(page), "approved");
  assert.equal(available(page), null);
  staleSubmit();
  assert.equal(writes(env).length, 1);
});

test("an open confirmation from before a manual Reload cannot commit once the new pair is published", async (t) => {
  const { env, page, model } = await setup(t, "draft");
  const dialog = page.find((node) => node.type === "Dialog");
  dialog.props.onOpenChange(true);
  env.render();
  const staleSubmit = submit(page);
  reload(env, page);
  staleSubmit();
  assert.equal(writes(env).length, 0, "an in-flight reload closes the old decision capability");
  await replyPair(env, pendingPair(env), model, model, "detail");
  staleSubmit();
  assert.equal(writes(env).length, 0, "even an identical agreed pair belongs to a new decision epoch");
  assert.equal(available(page), "Approve policy", "the operator can open a fresh confirmation");
});

for (const [label, patch] of [
  ["wrong company", { company_id: 2 }],
  ["wrong policy", { policy_version_id: 8 }],
  ["wrong transition", { status: "revoked", decisions }],
  ["immutable metadata changed", { content_sha256: "b".repeat(64) }],
]) {
  test(`POST acknowledgement with ${label} is not authoritative`, async (t) => {
    const { env, page } = await setup(t, "draft");
    page.find((node) => node.type === "Dialog").props.onOpenChange(true);
    env.render();
    const staleSubmit = submit(page);
    staleSubmit();
    env.render();
    const post = env.lastRequest(`${detail()}/approve`);
    await env.reply(post, { ...version("approved"), ...patch });
    assert.ok(errorText(page));
    assert.notEqual(displayed(page), "approved");
    assert.equal(available(page), null);
    staleSubmit();
    assert.equal(writes(env).length, 1);
  });
}

test("both reads agreeing on changed immutable metadata cannot replace the acknowledged version", async (t) => {
  const { env, page } = await setup(t, "draft");
  const { pair, next } = await mutate(env, page, "draft", "approved");
  const changed = { ...next, content_sha256: "b".repeat(64) };
  await replyPair(env, pair, changed, changed, "detail");
  assert.match(errorText(page), /reload/i);
  assert.equal(available(page), null);
  assert.equal(displayed(page), "approved");
});

test("cancel and re-open invalidates the previous dialog's submit handler", async (t) => {
  const { env, page } = await setup(t, "draft");
  const dialog = () => page.find((node) => node.type === "Dialog");
  dialog().props.onOpenChange(true);
  env.render();
  const canceledSubmit = submit(page);
  dialog().props.onOpenChange(false);
  env.render();
  assert.equal(form(page), undefined);

  dialog().props.onOpenChange(true);
  env.render();
  canceledSubmit();
  assert.equal(writes(env).length, 0, "an older confirmation must stay invalid after re-opening");
  const currentSubmit = submit(page);
  currentSubmit();
  assert.equal(writes(env).length, 1, "the current confirmation may submit");
});

test("an editable decision error renders a new handler without restoring the previous handler", async (t) => {
  const { env, page } = await setup(t, "draft");
  page.find((node) => node.type === "Dialog").props.onOpenChange(true);
  env.render();
  const staleSubmit = submit(page);
  staleSubmit();
  env.render();
  await env.reply(env.lastRequest(`${detail()}/approve`), {}, 422);
  assert.ok(page.find((node) => node.props.children === "Invalid policy data. Check the fields and JSON values."));
  staleSubmit();
  assert.equal(writes(env).length, 1);
  submit(page)();
  assert.equal(writes(env).length, 2, "the current confirmation can be corrected and resubmitted");
});

async function overview(t, versions) {
  t.mock.method(globalThis, "FormData", function fromTestForm(formData) {
    return formData;
  });
  const env = fixture(t, { defer: (call) => call.path.includes("/policy-versions") });
  env.visit(`${programs}?company=1`);
  const page = env.programsPage({ renderPolicies: true });
  await env.reply(env.lastRequest(), [A, B]);
  await env.reply(env.lastRequest(collection()), versions);
  return { env, page };
}

const textBlock = (page, value) => page.find((node) => node.type === "pre" && node.props.children === value);

test("opening a program reads the current document, not the newer draft, and keeps history collapsed", async (t) => {
  const active = version("approved");
  const draft = version("draft", 1, 8);
  const { env, page } = await overview(t, [draft, active, version("approved", 1, 3)]);
  assert.equal(available(page), null);
  await env.reply(env.lastRequest(detail()), document(active));
  assert.ok(textBlock(page, "rules for this policy"));
  assert.ok(page.find((node) => node.props.children === "Current policy"));
  assert.equal(available(page), "Revoke policy");
  const history = page.find((node) => node.type === "details");
  assert.ok(history && !history.props.open);
  assert.equal(browser.location.search, "?company=1");
  assert.equal(
    env.calls.some((call) => call.path === detail(1, 8)),
    false,
  );
  button(page, "Review draft #8").props.onClick();
  env.render();
  assert.equal(browser.location.search, "?company=1&policy=8");
  assert.equal(textBlock(page, "rules for this policy"), undefined);
  await env.reply(env.lastRequest(collection()), [draft, active]);
  await env.reply(env.lastRequest(detail(1, 8)), { ...document(draft), source_document: "edited rules" });
  assert.ok(textBlock(page, "edited rules"));
  assert.equal(available(page), "Approve policy");
  assert.equal(writes(env).length, 0);
});

test("editing rules appends a draft with the exact proposal and opens it for a separate decision", async (t) => {
  const active = version("approved");
  const { env, page } = await overview(t, [active]);
  const source = "Оригинал\nУсловия программы";
  const normalized = '{"limit":9007199254740993}';
  const ambiguous = '["Уточнить срок"]';
  const original = { ...document(active), source_document: source, ambiguities: JSON.parse(ambiguous) };
  await env.reply(env.lastRequest(detail()), original);
  button(page, "Edit as new draft").props.onClick();
  env.render();
  const fields = new Map();
  for (const [name, value] of Object.entries({
    source_document: source,
    normalized_policy: "{}",
    ambiguities: ambiguous,
    source_type: active.source_type,
    source_url: active.source_url,
    version_label: active.version_label,
  })) {
    const field = page.find((node) => node.props.name === name);
    assert.equal(field.props.defaultValue, value, name);
    fields.set(name, field.props.defaultValue);
  }
  const edited = `${source}\nДополнение`;
  fields.set("source_document", edited);
  fields.set("normalized_policy", normalized);
  form(page).props.onSubmit({ currentTarget: fields, preventDefault: () => undefined });
  env.render();
  const [post] = writes(env);
  assert.equal(post.path, collection());
  assert.ok(post.body.includes(normalized));
  assert.equal(JSON.parse(post.body).source_document, edited);
  assert.equal(Object.hasOwn(JSON.parse(post.body), "status"), false);
  const draft = version("draft", 1, 8);
  await env.reply(post, draft, 201);
  assert.equal(browser.location.search, "?company=1&policy=8");
  await env.reply(env.lastRequest(collection()), [draft, active]);
  const raw = JSON.stringify({ ...original, ...draft, source_document: edited }).replace(
    '"normalized_policy":{}',
    `"normalized_policy":${normalized}`,
  );
  env.lastRequest(detail(1, 8)).resolve(new Response(raw));
  await env.flush();
  for (const value of [edited, normalized, ambiguous]) assert.ok(textBlock(page, value));
  assert.ok(page.find((node) => node.props.children === "Current policy: revision #7"));
  assert.equal(available(page), "Approve policy");
  assert.equal(writes(env).length, 1);
  env.visit(`${programs}?company=1`);
  await env.reply(env.lastRequest(collection()), [draft, active]);
  await env.reply(env.lastRequest(detail()), original);
  assert.ok(textBlock(page, source));
  assert.equal(textBlock(page, edited), undefined);
});

const noCurrent = (page) => page.find((node) => node.props.children === "No policy is currently in effect.");
const revocationNotice = (page) =>
  page.find(
    (node) =>
      node.props.children === "Policy revision #7 was revoked. It no longer authorizes new or queued external actions.",
  );

test("revoking the current policy removes it immediately and never restores a previous approval on reopen", async (t) => {
  const active = version("approved");
  const prior = version("approved", 1, 3);
  const draft = version("draft", 1, 8);
  const { env, page } = await overview(t, [draft, active, prior]);
  await env.reply(env.lastRequest(detail()), document(active));
  page.find((node) => node.type === "Dialog").props.onOpenChange(true);
  env.render();
  submit(page)();
  const revoked = version("revoked");
  await env.reply(env.lastRequest(`${detail()}/revoke`), revoked);
  assert.equal(textBlock(page, "rules for this policy"), undefined);
  assert.equal(available(page), null);
  assert.ok(revocationNotice(page), "an acknowledged revocation must be visible before the reload");
  await env.reply(env.lastRequest(), [A, B]);
  await env.reply(env.lastRequest(collection()), [draft, revoked, prior]);
  assert.ok(noCurrent(page));
  assert.ok(revocationNotice(page));
  assert.ok(button(page, "Review draft #8"));
  page.unmount();
  const reopened = env.programsPage({ renderPolicies: true });
  await env.reply(env.lastRequest(), [A, B]);
  await env.reply(env.lastRequest(collection()), [draft, revoked, prior]);
  assert.ok(noCurrent(reopened));
  assert.ok(revocationNotice(reopened));
  assert.equal(available(reopened), null);
  assert.equal(
    env.calls.some((call) => call.path === detail(1, 3)),
    false,
  );
  assert.equal(writes(env).length, 1);
  const entry = reopened.find(
    (node) => node.type === "Button" && node.props.variant === "link" && node.props.children.includes(7),
  );
  entry.props.onClick();
  env.render();
  assert.equal(browser.location.search, "?company=1&policy=7");
  await env.reply(env.lastRequest(collection()), [draft, revoked, prior]);
  await env.reply(env.lastRequest(detail()), document(revoked));
  assert.ok(textBlock(reopened, "rules for this policy"));
  assert.ok(reopened.find((node) => node.props.children === "Historical policy decisions"));
  for (const [label, dateTime] of [
    ["Approval recorded", "2026-01-03T00:00:00Z"],
    ["Revocation recorded", "2026-01-04T00:00:00Z"],
  ]) {
    assert.ok(
      reopened.find(
        ({ type, props }) =>
          type === "li" &&
          Array.isArray(props.children) &&
          props.children.filter((child) => typeof child === "string" || typeof child === "number").join("") ===
            `${label} · Operator #1 · `,
      ),
    );
    assert.ok(reopened.find((node) => node.type === "time" && node.props.dateTime === dateTime));
  }
  assert.equal(
    reopened.find(({ props }) => [props.children].flat().includes("Operator reviewed")),
    undefined,
  );
  assert.equal(available(reopened), null);
  assert.ok(noCurrent(reopened));
});

test("a newly approved policy replaces the revocation notice", async (t) => {
  const revoked = version("revoked");
  const { env, page } = await overview(t, [revoked]);
  assert.ok(revocationNotice(page));
  reload(env, page);
  const current = version("approved", 1, 8);
  await env.reply(env.lastRequest(collection()), [current, revoked]);
  await env.reply(env.lastRequest(detail(1, 8)), document(current));
  assert.equal(available(page), "Revoke policy");
  assert.equal(revocationNotice(page), undefined);
  assert.equal(noCurrent(page), undefined);
});

test("a draft alone is not current and a foreign policy link cannot display a document or decision", async (t) => {
  const { env, page } = await overview(t, [version("draft")]);
  assert.ok(noCurrent(page));
  assert.equal(revocationNotice(page), undefined);
  assert.equal(available(page), null);
  assert.ok(button(page, "Review draft #7"));
  env.visit(selectedRoute(2));
  await env.reply(env.lastRequest(), [A, B]);
  await env.reply(env.lastRequest(collection(2)), []);
  await env.reply(env.lastRequest(detail(2)), {}, 404);
  assert.match(errorText(page), /not found/i);
  assert.equal(available(page), null);
  assert.equal(
    page.find((node) => node.type === "pre"),
    undefined,
  );
  assertStored(null);
  assert.equal(writes(env).length, 0);
});

test("an older response after seeing a revocation cannot republish the document as current", async (t) => {
  const { env, page } = await overview(t, [version("revoked")]);
  assert.ok(noCurrent(page));
  reload(env, page);
  const stale = version("approved");
  await env.reply(env.lastRequest(collection()), [stale]);
  await env.reply(env.lastRequest(detail()), document(stale));
  assert.equal(available(page), null);
  assert.equal(textBlock(page, "rules for this policy"), undefined);
  assert.match(errorText(page), /reload/i);
});

test("publishing a new route before cleanup prevents the previous program's automatic detail request", async (t) => {
  const env = fixture(t, { defer: (call) => call.path.includes("/policy-versions") });
  env.visit(`${programs}?company=1`);
  const page = env.programsPage({ renderPolicies: true });
  await env.reply(env.lastRequest(), [A, B]);
  browser.history.pushState(null, "", `${programs}?company=2`);
  await env.reply(env.lastRequest(collection()), [version("approved")]);
  assert.equal(
    env.calls.some((call) => call.path === detail()),
    false,
  );
  assert.equal(available(page), null);
});

for (const first of ["approved", "revoked"]) {
  test(`two IDs for the same revision cannot establish a current policy (${first} first)`, async (t) => {
    const active = version("approved");
    const revoked = { ...version("revoked", 1, 8), revision: 7 };
    const { env, page } = await overview(t, first === "approved" ? [active, revoked] : [revoked, active]);
    assert.match(errorText(page), /reload/i);
    assert.equal(
      env.calls.some((call) => call.path === detail()),
      false,
    );
    assert.equal(available(page), null);
  });
}

test("refresh hides superseded rules while the new current document is loading", async (t) => {
  const active = version("approved");
  const { env, page } = await overview(t, [active]);
  await env.reply(env.lastRequest(detail()), document(active));
  reload(env, page);
  const next = version("approved", 1, 8);
  await env.reply(env.lastRequest(collection()), [next, version("revoked")]);
  assert.equal(textBlock(page, "rules for this policy"), undefined);
  assert.equal(available(page), null);
  await env.reply(env.lastRequest(detail(1, 8)), { ...document(next), source_document: "new rules" });
  assert.ok(textBlock(page, "new rules"));
});

for (const status of [403, 503]) {
  test(`current document HTTP ${status} only keeps history navigation for a temporary outage`, async (t) => {
    const active = version("approved");
    const draft = version("draft", 1, 8);
    const { env, page } = await overview(t, [draft, active]);
    await env.reply(env.lastRequest(detail()), {}, status);
    assert.ok(errorText(page));
    assert.equal(available(page), null);
    assert.equal(Boolean(page.find((node) => node.type === "summary")), status === 503);
    const review = button(page, "Review draft #8");
    assert.equal(Boolean(review), status === 503);
    if (status === 503) {
      review.props.onClick();
      env.render();
      await env.reply(env.lastRequest(collection()), [draft, active]);
      await env.reply(env.lastRequest(detail(1, 8)), document(draft));
      assert.equal(available(page), "Approve policy");
    }
  });
}

async function draftEditor(t) {
  const { env, page } = await overview(t, []);

  const openDraft = () => {
    const trigger = page.find(
      (node) =>
        node.type === "Button" && Array.isArray(node.props.children) && node.props.children.includes("Create draft"),
    );
    trigger.props.onClick();
    env.render();
  };
  const draftSubmit = (document) => {
    const handler = form(page).props.onSubmit;
    return () =>
      handler({
        currentTarget: new Map([
          ["source_type", "manual"],
          ["source_document", document],
          ["normalized_policy", "{}"],
        ]),
        preventDefault: () => undefined,
      });
  };

  return { env, page, openDraft, draftSubmit };
}

test("a draft ACK between URL publication and unmount cannot navigate back to A", async (t) => {
  const { env, openDraft, draftSubmit } = await draftEditor(t);
  openDraft();
  draftSubmit("draft A")();
  const post = env.lastRequest(collection());
  browser.history.pushState(null, "", `${programs}?company=2&x=3#keep`);
  browser.dispatchEvent(new Event("popstate"));
  await env.reply(post, version("draft"), 201);
  assert.equal(browser.location.search + browser.location.hash, "?company=2&x=3#keep");
  assertStored(null);
  await env.reply(env.lastRequest(), [A, B]);
  assertStored(B);
  assert.equal(
    env.calls.some((call) => call.path === detail()),
    false,
  );
});

test("a missing policy clears A for Tasks and a consistent Reload can confirm A again", async (t) => {
  const { env, page } = await setup(t, "draft");
  assertStored(A);
  env.visit(selectedRoute(1, 999));
  const pair = pendingPair(env, 1, 999);
  await env.reply(pair.list, []);
  await env.reply(pair.detail, {}, 404);
  assert.match(errorText(page), /not found/i);
  assertStored(null);
  const tasks = env.tasksPage();
  assert.ok(env.calls.some((call) => call.path === "/api/tasks"));
  assert.equal(
    env.calls.some((call) => call.path === "/api/tasks?company=1"),
    false,
  );
  tasks.unmount();
  reload(env, page);
  await env.reply(env.lastRequest(), [A, B]);
  assertStored(null);
  const model = version("draft", 1, 999);
  await replyPair(env, pendingPair(env, 1, 999), model, model, "list");
  assertStored(A);
  assert.equal(available(page), "Approve policy");
});

test("a torn comparison pair cannot be displayed as a valid diff", async (t) => {
  const { env, page } = await setup(t, "draft");
  page.find((node) => node.type === "NativeSelect" && node.props.id).props.onChange({ currentTarget: { value: "17" } });
  env.render();
  await env.reply(env.lastRequest(detail(1, 17)), document(version("revoked", 1, 17)));
  assert.match(errorText(page), /reload/i);
  assert.equal(available(page), null);
  assert.equal(writes(env).length, 0);
});

test("a canceled draft and an errored draft submit cannot replay their old handlers", async (t) => {
  const { env, page, openDraft, draftSubmit } = await draftEditor(t);
  openDraft();
  const canceled = draftSubmit("canceled");
  button(page, "Cancel").props.onClick();
  canceled();
  env.render();
  assert.equal(form(page), undefined);
  openDraft();
  canceled();
  assert.equal(writes(env).length, 0);

  const rejected = draftSubmit("uncorrected");
  rejected();
  rejected();
  env.render();
  assert.equal(writes(env).length, 1);
  await env.reply(env.lastRequest(collection()), {}, 422);
  assert.ok(page.find((node) => node.props.children === "Invalid policy data. Check the fields and JSON values."));
  canceled();
  rejected();
  assert.equal(writes(env).length, 1);
  const corrected = draftSubmit("corrected");
  corrected();
  corrected();
  assert.equal(writes(env).length, 2);
  const [first, second] = writes(env);
  assert.deepEqual(
    [first, second].map((call) => JSON.parse(call.body).source_document),
    ["uncorrected", "corrected"],
  );
});

test("comparison failure unmounts and invalidates the open production confirmation", async (t) => {
  const { env, page } = await setup(t, "draft");
  const select = page.find((node) => node.type === "NativeSelect" && node.props.id);
  select.props.onChange({ currentTarget: { value: "17" } });
  env.render();
  page.find((node) => node.type === "Dialog").props.onOpenChange(true);
  env.render();
  const staleSubmit = submit(page);
  await env.reply(env.lastRequest(detail(1, 17)), {}, 503);
  assert.ok(errorText(page));
  assert.equal(available(page), null);
  staleSubmit();
  assert.equal(writes(env).length, 0);
});

test("duplicate selected entries cannot supply an unambiguous decision epoch", async (t) => {
  const { env, page, model } = await setup(t, "draft");
  reload(env, page);
  const pair = pendingPair(env);
  await env.reply(pair.list, [model, model]);
  await env.reply(pair.detail, document(model));
  assert.match(errorText(page), /reload/i);
  assert.equal(available(page), null);
});

test("even two agreeing reads cannot rewrite the recorded decision prefix", async (t) => {
  const { env, page } = await setup(t, "draft");
  const { pair, staleSubmit } = await mutate(env, page, "draft", "approved");
  const changed = { ...version("revoked"), decisions: [{ ...decisions[0], actor_id: 2 }, decisions[1]] };
  await replyPair(env, pair, changed, changed, "detail");
  assert.match(errorText(page), /reload/i);
  assert.equal(displayed(page), "approved");
  staleSubmit();
  assert.equal(writes(env).length, 1);
});

for (const failed of ["list", "detail"]) {
  test(`a failed ${failed} GET releases busy and cancels its pending sibling`, async (t) => {
    const { env, page, model } = await setup(t, "draft");
    reload(env, page);
    const pair = pendingPair(env);
    const sibling = failed === "list" ? pair.detail : pair.list;
    await env.reply(pair[failed], {}, 503);
    assert.ok(errorText(page));
    assert.equal(sibling.signal.aborted, true);
    assert.equal(available(page), null);
    reload(env, page);
    await replyPair(env, pendingPair(env), model, model, "list");
    await env.reply(sibling, {}, 401);
    assert.equal(errorText(page), undefined);
    assert.equal(available(page), "Approve policy");
    assert.equal(writes(env).length, 0);
  });
}

test("failed retries keep the acknowledged status without redisplaying a document or unlocking decisions", async (t) => {
  const { env, page, model } = await setup(t, "draft");
  const { pair, next, staleSubmit } = await mutate(env, page, "draft", "approved");
  await replyPair(env, pair, next, model, "list");
  for (const [listed, selected] of [
    [model, model],
    [next, "fail"],
    [model, next],
  ]) {
    reload(env, page);
    assert.equal(
      page.find((node) => node.type === "pre"),
      undefined,
    );
    await replyPair(env, pendingPair(env), listed, selected, "detail");
    assert.ok(errorText(page));
    assert.equal(displayed(page), "approved");
    assert.equal(available(page), null);
    staleSubmit();
    assert.equal(writes(env).length, 1);
  }
  reload(env, page);
  await replyPair(env, pendingPair(env), next, next, "list");
  assert.equal(available(page), "Revoke policy");
});

async function reopenFromHistory(env, page, listed) {
  const back = page.find(
    (node) =>
      node.type === "Button" && Array.isArray(node.props.children) && node.props.children.includes("Program policy"),
  );
  assert.ok(back, "the rendered detail must offer a return to the program");
  back.props.onClick();
  env.render();
  await env.reply(env.lastRequest(collection()), [listed]);
  if (listed.status === "approved") await env.reply(env.lastRequest(detail()), document(listed));
  assert.ok(page.find((node) => node.type === "summary" && node.props.children === "Version history"));
  const entry = page.find((node) => node.type === "Button" && node.props.variant === "link");
  assert.ok(entry, "the rendered version-history row must be selectable");
  entry.props.onClick();
  env.render();
  return pendingPair(env);
}

for (const order of ["list", "detail"]) {
  for (const [before, after] of [
    ["draft", "approved"],
    ["approved", "revoked"],
  ]) {
    test(`history reopen preserves the ${after} mutation floor (${order} first)`, async (t) => {
      const { env, page, model } = await setup(t, before);
      const { pair, next, staleSubmit } = await mutate(env, page, before, after);
      await replyPair(env, pair, next, next, order);
      assert.equal(displayed(page), after);
      const reopened = await reopenFromHistory(env, page, next);
      await replyPair(env, reopened, model, model, order, () => assert.equal(available(page), null));
      assert.equal(available(page), null, "an older pair must not restore a decision");
      assert.equal(displayed(page), after, "show the acknowledged floor, not the stale GET pair");
      assert.match(errorText(page), /reload/i);
      assert.equal(
        page.find((node) => node.type === "pre"),
        undefined,
      );
      assert.equal(
        page.find((node) => node.type === "Dialog"),
        undefined,
      );
      staleSubmit();
      assert.equal(writes(env).length, 1);

      reload(env, page);
      await replyPair(env, pendingPair(env), next, next, order);
      assert.equal(errorText(page), undefined);
      assert.equal(displayed(page), after);
      assert.equal(available(page), actions[after]);
      assert.ok(page.find((node) => node.type === "pre"));
      staleSubmit();
      assert.equal(writes(env).length, 1);
    });
  }
}

test("a duplicate unselected policy blocks decisions and leaves the previous snapshot intact", async (t) => {
  const { env, page, model } = await setup(t, "approved");
  const duplicate = version("draft", 1, 17);
  reload(env, page);
  const pair = pendingPair(env);
  await env.reply(pair.detail, document(model));
  await env.reply(pair.list, [model, duplicate, version("revoked", 1, 17)]);
  assert.match(errorText(page), /reload/i);
  assert.equal(available(page), null);
  assert.equal(displayed(page), "approved");

  reload(env, page);
  await replyPair(env, pendingPair(env), model, model, "list");
  assert.equal(errorText(page), undefined);
  assert.equal(available(page), "Revoke policy");
  assert.equal(writes(env).length, 0);
});

test("policy floors are isolated across both dimensions and retained after A → B → A", async (t) => {
  const { env, page, model } = await setup(t, "draft");
  const { pair, next, staleSubmit } = await mutate(env, page, "draft", "approved");
  await replyPair(env, pair, next, next, "list");

  env.visit(selectedRoute(1, 17));
  const otherVersion = version("draft", 1, 17);
  await replyPair(env, pendingPair(env, 1, 17), otherVersion, otherVersion, "detail");
  assert.equal(available(page), "Approve policy");
  assert.equal(errorText(page), undefined);

  env.visit(selectedRoute(2, 7));
  await env.reply(env.lastRequest(), [A, B]);
  const otherCompany = version("draft", 2, 7);
  await replyPair(env, pendingPair(env, 2, 7), otherCompany, otherCompany, "list");
  assert.equal(available(page), "Approve policy");
  assert.equal(errorText(page), undefined);

  env.visit(selectedRoute());
  await env.reply(env.lastRequest(), [A, B]);
  await replyPair(env, pendingPair(env), model, model, "detail");
  assert.equal(displayed(page), "approved");
  assert.match(errorText(page), /reload/i);
  assert.equal(available(page), null);
  staleSubmit();
  assert.equal(writes(env).length, 1);
});

test("unmounting Programs discards the strongest floor without persisting policy data", async (t) => {
  const { env, page, model } = await setup(t, "draft");
  const persisted = t.mock.method(localStorage, "setItem");
  const { pair, next, staleSubmit } = await mutate(env, page, "draft", "approved");
  await replyPair(env, pair, next, next, "detail");
  const dialog = page.find((node) => node.type === "Dialog");
  dialog.props.onOpenChange(true);
  env.render();
  const revokeSubmit = submit(page);
  revokeSubmit();
  revokeSubmit();
  env.render();
  assert.equal(writes(env).length, 2);
  const revoked = version("revoked");
  await env.reply(env.lastRequest(`${detail()}/revoke`), revoked);
  await replyPair(env, pendingPair(env), revoked, revoked, "list");
  assert.equal(displayed(page), "revoked");

  page.unmount();
  env.visit("/function/tasks");
  assert.equal(browser.location.pathname, "/function/tasks");
  env.visit(selectedRoute());
  const returned = env.programsPage({ renderPolicies: true });
  await env.reply(env.lastRequest(), [A, B]);
  await replyPair(env, pendingPair(env), next, next, "list");
  assert.equal(displayed(returned), "approved");
  assert.equal(errorText(returned), undefined);
  assert.equal(available(returned), "Revoke policy");

  reload(env, returned);
  await replyPair(env, pendingPair(env), model, model, "detail");
  assert.equal(displayed(returned), "approved");
  assert.match(errorText(returned), /reload/i);
  staleSubmit();
  revokeSubmit();
  assert.equal(writes(env).length, 2);
  assertStored(A);
  assert.ok(persisted.mock.callCount() > 0, "observe at least one real company-filter write");
  for (const {
    arguments: [key, value],
  } of persisted.mock.calls) {
    assert.equal(key, "artex-active-company", "policy state must not create persistent keys");
    assert.deepEqual(Object.keys(JSON.parse(value).state).sort(), ["companyId", "companyName"]);
  }
});

test("valid POST stores the floor before a canceled verification; List alone does not advance it", async (t) => {
  const { env, page, model } = await setup(t, "draft");
  const { pair, next, staleSubmit } = await mutate(env, page, "draft", "approved");
  // The List says revoked, but the incomplete pair cannot advance the acknowledged approved floor.
  await env.reply(pair.list, [version("revoked")]);
  env.visit(`${programs}?company=1`);
  assert.equal(pair.detail.signal.aborted, true);
  await env.reply(env.lastRequest(collection()), [model]);
  assert.equal(displayed(page), "approved");

  env.visit(selectedRoute());
  await replyPair(env, pendingPair(env), model, model, "list");
  await env.reply(pair.detail, document(version("revoked")));
  assert.equal(displayed(page), "approved");
  assert.match(errorText(page), /reload/i);
  assert.equal(available(page), null);
  staleSubmit();
  assert.equal(writes(env).length, 1);

  reload(env, page);
  await replyPair(env, pendingPair(env), next, next, "detail");
  assert.equal(errorText(page), undefined);
  assert.equal(available(page), "Revoke policy");
});

test("an agreed read advances the floor across History and Detail even without a POST", async (t) => {
  const { env, page, model } = await setup(t, "approved");
  const reopened = await reopenFromHistory(env, page, model);
  const stale = version("draft");
  await replyPair(env, reopened, stale, stale, "list");
  assert.match(errorText(page), /reload/i);
  assert.equal(displayed(page), "approved");
  assert.equal(available(page), null);
  assert.equal(writes(env).length, 0);
});

test("history without a selected policy rejects the whole list on any duplicate ID", async (t) => {
  const { env, page, model } = await setup(t, "approved");
  env.visit(`${programs}?company=1`);
  const duplicate = version("draft", 1, 17);
  await env.reply(env.lastRequest(collection()), [model, duplicate, version("revoked", 1, 17)]);
  assert.match(errorText(page), /reload/i);
  assert.equal(
    page.find((node) => node.type === "Table"),
    undefined,
  );
  assert.equal(
    page.find((node) => node.type === "Button" && node.props.variant === "link"),
    undefined,
  );

  reload(env, page);
  await env.reply(env.lastRequest(collection()), [model, duplicate]);
  await env.reply(env.lastRequest(detail()), document(model));
  assert.equal(errorText(page), undefined);
  assert.ok(page.find((node) => node.type === "Table"));
  assert.ok(page.find((node) => node.type === "Button" && node.props.variant === "link"));
  assert.equal(writes(env).length, 0);
});

test("a duplicate list during compare cannot restore comparison or decision capabilities", async (t) => {
  const { env, page, model } = await setup(t, "approved");
  const duplicate = version("draft", 1, 17);
  page
    .find((node) => node.type === "NativeSelect" && node.props.id)
    .props.onChange({
      currentTarget: { value: "17" },
    });
  env.render();
  const compare = env.lastRequest(detail(1, 17));
  reload(env, page);
  const pair = pendingPair(env);
  assert.equal(compare.signal.aborted, true);
  await env.reply(pair.list, [model, duplicate, version("revoked", 1, 17)]);
  await env.reply(pair.detail, document(model));
  await env.reply(compare, document(duplicate));
  assert.match(errorText(page), /reload/i);
  assert.equal(available(page), null);
  assert.equal(
    page.find((node) => node.type === "NativeSelect" && node.props.id),
    undefined,
  );
  assert.equal(displayed(page), "approved");
  assert.equal(writes(env).length, 0);
});

test("changing Compare selection invalidates the previously opened dialog handler", async (t) => {
  const { env, page } = await setup(t, "draft");
  page.find((node) => node.type === "Dialog").props.onOpenChange(true);
  env.render();
  const old = submit(page);
  page
    .find((node) => node.type === "NativeSelect" && node.props.id)
    .props.onChange({
      currentTarget: { value: "17" },
    });
  env.render();
  old();
  assert.equal(writes(env).length, 0);
  await env.reply(env.lastRequest(detail(1, 17)), document(version("draft", 1, 17)));
  old();
  assert.equal(writes(env).length, 0);
  assert.equal(available(page), "Approve policy");
  page.find((node) => node.type === "Dialog").props.onOpenChange(true);
  env.render();
  submit(page)();
  assert.equal(writes(env).length, 1);
});

test("a delayed mutation acknowledgement cannot seed a remounted Programs page", async (t) => {
  const { env, page, model } = await setup(t, "draft");
  page.find((node) => node.type === "Dialog").props.onOpenChange(true);
  env.render();
  const oldSubmit = submit(page);
  oldSubmit();
  env.render();
  const post = env.lastRequest(`${detail()}/approve`);
  page.unmount();
  assert.equal(post.signal.aborted, true);

  const returned = env.programsPage({ renderPolicies: true });
  await env.reply(env.lastRequest(), [A, B]);
  await replyPair(env, pendingPair(env), model, model, "list");
  await env.reply(post, version("approved"));
  oldSubmit();
  assert.equal(displayed(returned), "draft");
  assert.equal(errorText(returned), undefined);
  assert.equal(available(returned), "Approve policy");
  assert.equal(writes(env).length, 1);
});

test("a fresh policy floor starts empty and accepts only metadata", () => {
  const owner = policySession();
  const model = version("approved");
  assert.equal(owner.accept(document(model)), false);
  assert.equal(owner.floor(1, 7), undefined);
  assert.equal(owner.accept(model), true);
  assert.deepEqual(owner.floor(1, 7), model);
  assert.equal(policySession().floor(1, 7), undefined);
});

test("Version history cannot display a lower status for an already confirmed version", async (t) => {
  const { env, page } = await setup(t, "approved");
  env.visit(`${programs}?company=1`);
  await env.reply(env.lastRequest(collection()), [version("draft")]);
  assert.equal(displayed(page), "approved");
  assert.equal(available(page), null);
  assert.equal(writes(env).length, 0);
});

for (const destination of ["/function/tasks?tab=overview#keep", "/function/programs?company=2"]) {
  test(`late 401 before cleanup must not redirect from ${destination}`, async (t) => {
    const { env, page } = await setup(t, "draft");
    reload(env, page);
    const pair = pendingPair(env);
    const directory = env.lastRequest();
    browser.history.pushState(null, "", destination);
    await env.reply(pair.detail, {}, 401);
    await env.reply(directory, {}, 401);
    assert.equal(browser.location.pathname + browser.location.search + browser.location.hash, destination);
    assert.equal(getToken(), "test-session");
  });
}

for (const [status, code, label] of [
  ["draft", "rules_verified", "Rules verified against the source"],
  ["approved", "rules_changed", "Program rules changed"],
]) {
  test(`a standard reason is optional and does not submit the ${status} decision`, async (t) => {
    const { env, page } = await setup(t, status);
    page.find((node) => node.type === "Dialog").props.onOpenChange(true);
    env.render();
    const reason = () => page.find(({ props }) => props.name === "reason");
    const selector = () =>
      page.find(({ type, props }) => type === "NativeSelect" && props["aria-label"] === "Standard reason (optional)");
    assert.equal(reason().props.value, "");
    assert.equal(selector().props.value, "");
    const option = page.find(({ type, props }) => type === "NativeSelectOption" && props.value === code);
    assert.equal(option.props.children, label);

    reason().props.onChange({ currentTarget: { value: "A private operator note" } });
    env.render();
    selector().props.onChange({ currentTarget: { value: code } });
    env.render();
    assert.equal(reason().props.value, "A private operator note");
    assert.equal(writes(env).length, 0);
    const replace = button(page, "Replace note with standard reason");
    assert.equal(replace.props.type, "button");
    replace.props.onClick();
    env.render();
    assert.equal(reason().props.value, label);
    assert.equal(writes(env).length, 0);

    form(page).props.onSubmit({
      currentTarget: { get: (name) => (name === "reason" ? reason().props.value : null) },
      preventDefault: () => undefined,
    });
    assert.equal(writes(env).length, 1);
    assert.deepEqual(JSON.parse(writes(env)[0].body), { expected_status: status, reason: label });
  });
}
