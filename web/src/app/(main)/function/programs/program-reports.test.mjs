import { clearSession, getToken } from "@/lib/auth";

import { A, B, fixture, programs } from "./company-harness.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const collection = "/api/companies/1/reports";
const detail = `${collection}/12`;
const metadata = { id: 12, company_id: A.id, status: "draft", revision: 1 };

function control(page, label) {
  const button = page.find((node) => node.props.children === label && typeof node.props.onClick === "function");
  assert.ok(button, `missing control: ${label}`);
  return button;
}

function click(env, page, label) {
  const { props } = control(page, label);
  assert.ok(!props.disabled, `disabled control: ${label}`);
  props.onClick();
  env.render();
}

function editor(page) {
  const field = page.find((node) => node.props.name === "markdown");
  assert.ok(field, "report editor is visible");
  return field.props;
}

function edit(env, page, value) {
  editor(page).onChange({ currentTarget: { value } });
  env.render();
}

function reportStatus(page, state) {
  assert.ok(
    page.find((node) => node.props.role === "status" && node.props.children === state),
    `status: ${state}`,
  );
}

async function setup(t, currentPolicy) {
  const policyCollection = "/api/companies/1/policy-versions";
  const env = fixture(t, { defer: ({ path }) => path.startsWith(collection) || path.startsWith(policyCollection) });
  env.visit(`${programs}?company=1`);
  const page = env.programsPage({ renderPolicies: true });
  await env.reply(env.lastRequest(), [A, B]);
  await env.reply(env.lastRequest(policyCollection), currentPolicy ? [currentPolicy] : []);
  if (currentPolicy) {
    await env.reply(env.lastRequest(`${policyCollection}/${currentPolicy.policy_version_id}`), {
      ...currentPolicy,
      source_document: "Current rules",
      normalized_policy: {},
      ambiguities: [],
    });
  }
  click(env, page, "Program reports");
  await env.reply(env.lastRequest(collection), [metadata]);
  return { env, page };
}

test("reopening a report links to its original rules, never the current rules for an unknown revision", async (t) => {
  const { env, page } = await setup(t, {
    company_id: A.id,
    policy_version_id: 38,
    revision: 2,
    version_label: "New rules",
    source_type: "manual",
    status: "approved",
    created_by: "user:1",
    created_at: "2026-01-02T00:00:00Z",
    content_sha256: "a".repeat(64),
    decisions: [{ status: "approved", actor_id: 1, reason: "Reviewed", decided_at: "2026-01-03T00:00:00Z" }],
  });
  const markdown = "# Сохранённый отчёт\n\n- Пункт  \n";
  const original = { ...metadata, status: "ready", markdown, policy_version_id: 20 };
  const rulesLink = () => page.find((node) => node.type === "a" && node.props.children === "View rules at creation");

  click(env, page, "Open report #12");
  await env.reply(env.lastRequest(detail), original);
  const link = rulesLink();
  assert.ok(link, "the report links to its source rules");
  assert.equal(link.props.href, `${programs}?company=1&policy=20`);
  assert.equal(link.props.target, "_blank");
  assert.equal(link.props.rel, "noopener noreferrer");
  assert.equal(editor(page).value, markdown);
  reportStatus(page, "Ready");

  // Open a separate older report whose policy was never recorded.
  const legacy = { ...metadata, id: 13, markdown, policy_version_id: null };
  click(env, page, "Refresh reports");
  await env.reply(env.lastRequest(collection), [{ ...metadata, id: 13 }, metadata]);
  click(env, page, "Open report #13");
  await env.reply(env.lastRequest(`${collection}/13`), legacy);
  assert.equal(rulesLink(), undefined);
  assert.equal(
    page.find((node) => node.props.role === "alert"),
    undefined,
  );
  assert.equal(editor(page).value, markdown);
  reportStatus(page, "Draft");

  click(env, page, "Open report #12");
  await env.reply(env.lastRequest(detail), original);
  assert.equal(rulesLink()?.props.href, `${programs}?company=1&policy=20`);
  assert.equal(editor(page).value, markdown);
  reportStatus(page, "Ready");
});

test("editing or marking Ready cannot accept a response that changes the report's source rules", async (t) => {
  const { env, page } = await setup(t);
  const original = { ...metadata, markdown: "# Отчёт", policy_version_id: 20 };
  click(env, page, "Open report #12");
  await env.reply(env.lastRequest(detail), original);

  click(env, page, "Mark ready");
  const ready = env.lastRequest(`${detail}/ready`);
  assert.deepEqual(JSON.parse(ready.body), { expected_revision: 1 });
  await env.reply(ready, { ...original, status: "ready", policy_version_id: 38 });
  assert.ok(page.find((node) => node.props.role === "alert"));
  reportStatus(page, "Draft");

  const markdown = "# Исправление";
  edit(env, page, markdown);
  click(env, page, "Save");
  const save = env.lastRequest(detail);
  assert.deepEqual(JSON.parse(save.body), { expected_revision: 1, markdown });
  await env.reply(save, { ...original, markdown, revision: 2, policy_version_id: null });
  assert.ok(page.find((node) => node.props.role === "alert"));
  assert.equal(editor(page).value, markdown);
  reportStatus(page, "Unsaved changes");
  assert.ok(page.find((node) => node.type === "a" && node.props.href === `${programs}?company=1&policy=20`));
});

test("operator marks the saved report Ready, and only a changed saved text returns it to Draft", async (t) => {
  const original = "# Наблюдения\r\n\r\n![вложение](https://example.invalid/image)\r\n";
  const displayed = original.replaceAll("\r\n", "\n");
  const updated = `${displayed}\nИзменённый текст`;
  const { env, page } = await savedDraft(t, original);
  reportStatus(page, "Draft");

  edit(env, page, updated);
  assert.ok(control(page, "Mark ready").props.disabled, "unsaved text cannot be marked Ready");
  edit(env, page, displayed);
  click(env, page, "Mark ready");
  const confirm = env.lastRequest(`${detail}/ready`);
  assert.equal(confirm.method, "POST");
  assert.deepEqual(JSON.parse(confirm.body), { expected_revision: 1 });
  const ready = { ...metadata, status: "ready", markdown: original };
  await env.reply(confirm, ready);
  reportStatus(page, "Ready");

  click(env, page, "Open report #12");
  const read = env.lastRequest(detail);
  assert.equal(read.method, "GET");
  await env.reply(read, ready);
  reportStatus(page, "Ready");

  click(env, page, "Save");
  const identical = env.lastRequest(detail);
  assert.equal(identical.method, "PUT");
  assert.deepEqual(JSON.parse(identical.body), { markdown: original, expected_revision: 1 });
  await env.reply(identical, ready);
  reportStatus(page, "Ready");

  edit(env, page, updated);
  reportStatus(page, "Unsaved changes");
  assert.equal(
    page.find((node) => node.props.role === "status" && node.props.children === "Ready"),
    undefined,
  );
  click(env, page, "Save");
  const change = env.lastRequest(detail);
  assert.deepEqual(JSON.parse(change.body), { markdown: updated, expected_revision: 1 });
  await env.reply(change, { ...metadata, markdown: updated, revision: 2 });
  reportStatus(page, "Draft");
  assert.equal(editor(page).value, updated);
  assert.ok(!control(page, "Mark ready").props.disabled);
  const writes = new Set([`PUT ${detail}`, `POST ${detail}/ready`]);
  for (const { method, path } of env.calls) {
    assert.ok(path.startsWith("/api/"), "no external requests");
    if (method !== "GET") assert.ok(writes.has(`${method} ${path}`), "only local report changes");
  }
});

async function savedDraft(t, markdown = "# Черновик") {
  const { env, page } = await setup(t);
  click(env, page, "Open report #12");
  await env.reply(env.lastRequest(detail), { ...metadata, markdown });
  return { env, page };
}

test("replacing the entire reviewed text can change just its line endings", async (t) => {
  const markdown = "# Первая\r\nВторая";
  const { env, page } = await savedDraft(t, markdown);
  click(env, page, "Mark ready");
  await env.reply(env.lastRequest(`${detail}/ready`), { ...metadata, markdown, status: "ready" });
  reportStatus(page, "Ready");
  const value = "# Первая\nВторая";
  // The visible textarea value is already LF, so a change event need not fire.
  let prevented = false;
  editor(page).onPaste({
    currentTarget: { selectionStart: 0, selectionEnd: value.length, value },
    clipboardData: { getData: () => value },
    preventDefault() {
      prevented = true;
    },
  });
  assert.equal(prevented, true);
  env.render();
  reportStatus(page, "Unsaved changes");
  click(env, page, "Save");
  const change = env.lastRequest(detail);
  assert.deepEqual(JSON.parse(change.body), { markdown: value, expected_revision: 1 });
  await env.reply(change, { ...metadata, revision: 2, markdown: value });
  reportStatus(page, "Draft");
});

test("a stale decision requires reopening and reviewing the new text", async (t) => {
  const { env, page } = await savedDraft(t);
  click(env, page, "Mark ready");
  await env.reply(env.lastRequest(`${detail}/ready`), { error: "changed" }, 409);
  assert.ok(page.find((node) => node.props.role === "alert"));
  reportStatus(page, "Draft");
  assert.ok(control(page, "Mark ready").props.disabled);
  click(env, page, "Open report #12");
  await env.reply(env.lastRequest(detail), { ...metadata, revision: 2, markdown: "# Новый текст" });
  assert.equal(editor(page).value, "# Новый текст");
  click(env, page, "Mark ready");
  const confirm = env.lastRequest(`${detail}/ready`);
  assert.deepEqual(JSON.parse(confirm.body), { expected_revision: 2 });
  await env.reply(confirm, { ...metadata, revision: 2, markdown: "# Новый текст", status: "ready" });
  reportStatus(page, "Ready");
});

test("a rejected session does not mark the report Ready and does not replay the decision", async (t) => {
  const { env, page } = await savedDraft(t);
  click(env, page, "Mark ready");
  const request = env.lastRequest(`${detail}/ready`);
  await env.reply(request, { error: "session expired" }, 401);
  assert.equal(getToken(), null);
  assert.ok(page.find((node) => node.props.role === "alert"));
  reportStatus(page, "Draft");
  assert.ok(control(page, "Mark ready").props.disabled);
  assert.equal(env.calls.filter(({ path }) => path === request.path).length, 1);
});

test("a missing session blocks a decision before it leaves the editor", async (t) => {
  const { env, page } = await savedDraft(t);
  clearSession();
  click(env, page, "Mark ready");
  await env.flush();
  assert.ok(page.find((node) => node.props.role === "alert"));
  assert.equal(
    env.calls.some(({ path }) => path.endsWith("/ready")),
    false,
  );
  reportStatus(page, "Draft");
});

test("a failed save leaves the saved state intact and keeps unsaved Markdown in the editor", async (t) => {
  const { env, page } = await savedDraft(t);
  edit(env, page, "# Изменения");
  click(env, page, "Save");
  await env.reply(env.lastRequest(detail), { error: "backend unavailable" }, 503);
  assert.ok(page.find((node) => node.props.role === "alert"));
  assert.equal(editor(page).value, "# Изменения");
  reportStatus(page, "Unsaved changes");
  assert.ok(page.find((node) => node.type === "span" && node.props.children === "Draft"));
  assert.ok(control(page, "Mark ready").props.disabled);
});

test("late or mismatched report data cannot appear in another program", async (t) => {
  const otherCollection = "/api/companies/2/reports";
  const env = fixture(t, { defer: ({ path }) => path.includes("/reports") || path.endsWith("/policy-versions") });
  env.visit(`${programs}?company=1`);
  const page = env.programsPage({ renderPolicies: true });
  await env.reply(env.lastRequest(), [A, B]);
  await env.reply(env.lastRequest("/api/companies/1/policy-versions"), []);
  click(env, page, "Program reports");
  await env.reply(env.lastRequest(collection), [metadata]);
  click(env, page, "Open report #12");
  const pending = env.lastRequest(detail);

  env.visit(`${programs}?company=2`);
  await env.reply(env.lastRequest(), [A, B]);
  await env.reply(env.lastRequest("/api/companies/2/policy-versions"), []);
  click(env, page, "Program reports");
  await env.reply(env.lastRequest(otherCollection), [{ ...metadata, id: 33, company_id: B.id }]);
  assert.ok(pending.signal.aborted);
  await env.reply(pending, { ...metadata, markdown: "Private to A" });
  assert.equal(
    page.find((node) => node.props.name === "markdown"),
    undefined,
  );

  click(env, page, "Open report #33");
  await env.reply(env.lastRequest(`${otherCollection}/33`), { ...metadata, id: 33, markdown: "Private to A" });
  assert.ok(page.find((node) => node.props.role === "alert"));
  assert.equal(
    page.find((node) => node.props.name === "markdown"),
    undefined,
  );
});

test("operator compares past report text, cancels without changing readiness, and restores the selected revision", async (t) => {
  const { env, page } = await setup(t);
  const ready = { ...metadata, revision: 3, status: "ready", markdown: "# Отчёт\n\nТекущий текст\n" };
  const attached = { id: 8, report_id: 12, company_id: A.id, filename: "notes.txt", size: 12 };
  const past = [
    { id: 92, report_id: 12, company_id: A.id, revision: 2 },
    { id: 81, report_id: 12, company_id: A.id, revision: 1 },
  ];
  const intermediate = { ...past[0], markdown: "# Отчёт\n\nПромежуточный текст\n" };
  const first = { ...past[1], markdown: "# Отчёт\r\n\r\n[Первый текст](https://example.invalid)  \r\n" };
  const history = `${detail}/revisions`;
  const writes = () => env.calls.filter(({ method }) => method !== "GET");
  const select = (label, revision) => {
    const field = page.find((node) => node.props.htmlFor && node.props.children === label);
    assert.ok(field, `missing label: ${label}`);
    const input = page.find(
      (node) => node.props.id === field.props.htmlFor && typeof node.props.onChange === "function",
    );
    assert.ok(input && !input.props.disabled, `cannot select: ${label}`);
    input.props.onChange({ target: { value: String(revision) } });
    env.render();
  };
  const diff = (tag, text) =>
    assert.ok(
      page.find((node) => node.type === tag && node.props.children?.[1]?.props.children === text),
      `comparison shows ${tag}: ${text}`,
    );
  async function open(current) {
    click(env, page, "Open report #12");
    await env.reply(env.lastRequest(detail), current);
    await env.reply(env.lastRequest(`${detail}/attachments`), [attached]);
  }
  async function compareHistory(revisions, previous) {
    click(env, page, "Revision history");
    await env.reply(env.lastRequest(history), revisions);
    await env.reply(env.lastRequest(`${history}/${previous.id}`), previous);
  }

  await open(ready);
  await compareHistory(past, intermediate);
  diff("del", "Промежуточный текст␊\n");
  diff("ins", "Текущий текст␊\n");
  reportStatus(page, "Ready");
  click(env, page, "Cancel");
  assert.deepEqual(writes(), []);
  assert.equal(editor(page).value, ready.markdown);
  reportStatus(page, "Ready");

  await compareHistory(past, intermediate);
  select("From revision", 1);
  assert.equal(
    page.find((node) => node.props.children === "Restore revision #2"),
    undefined,
  );
  await env.reply(env.lastRequest(`${history}/81`), first);
  diff("del", "# Отчёт␍␊\n␍␊\n[Первый текст](https://example.invalid)  ␍␊\n");
  select("To revision", 2);
  await env.reply(env.lastRequest(`${history}/81`), first);
  await env.reply(env.lastRequest(`${history}/92`), intermediate);
  diff("ins", intermediate.markdown.replaceAll("\n", "␊\n"));
  reportStatus(page, "Ready");
  click(env, page, "Restore revision #1");
  const restore = env.lastRequest(`${history}/81/restore`);
  assert.equal(restore.method, "POST");
  assert.deepEqual(JSON.parse(restore.body), { expected_revision: 3 });
  const restored = { ...ready, revision: 4, status: "draft", markdown: first.markdown };
  await env.reply(restore, restored);
  assert.equal(editor(page).value, first.markdown);
  assert.ok(page.find((node) => node.props.children === attached.filename));
  reportStatus(page, "Draft");
  assert.deepEqual(writes(), [restore]);

  await open(restored);
  reportStatus(page, "Draft");
  assert.equal(editor(page).value, first.markdown);
  const formerHead = { id: 99, report_id: 12, company_id: A.id, revision: 3 };
  await compareHistory([formerHead, ...past], { ...formerHead, markdown: ready.markdown });
  select("From revision", 2);
  await env.reply(env.lastRequest(`${history}/92`), intermediate);
  diff("del", intermediate.markdown.replaceAll("\n", "␊\n"));
});

test("pending, foreign or stale comparisons never replace displayed text", async (t) => {
  const { env, page } = await setup(t);
  const ready = { ...metadata, revision: 3, status: "ready", markdown: "# Проверено\n" };
  const summary = { id: 21, report_id: 12, company_id: A.id, revision: 2 };
  const source = { ...summary, markdown: "# Ранний текст\n" };
  const history = `${detail}/revisions`;
  const revision = `${history}/${source.id}`;
  click(env, page, "Open report #12");
  await env.reply(env.lastRequest(detail), ready);
  edit(env, page, "Несохранённый текст");
  assert.ok(control(page, "Revision history").props.disabled);
  assert.equal(editor(page).value, "Несохранённый текст");
  edit(env, page, ready.markdown);

  click(env, page, "Revision history");
  await env.reply(env.lastRequest(history), [summary]);
  const pending = env.lastRequest(revision);
  click(env, page, "Cancel");
  assert.equal(pending.signal.aborted, true);
  await env.reply(pending, source);
  assert.equal(
    page.find((node) => node.props.children === "Restore revision #2"),
    undefined,
  );
  reportStatus(page, "Ready");
  assert.equal(editor(page).value, ready.markdown);

  click(env, page, "Revision history");
  await env.reply(env.lastRequest(history), [summary]);
  await env.reply(env.lastRequest(revision), { ...source, report_id: 13, markdown: "Чужой отчёт" });
  assert.ok(page.find((node) => node.props.role === "alert"));
  assert.equal(
    page.find((node) => node.props.children === "Restore revision #2" || node.props.children === "Чужой отчёт"),
    undefined,
  );
  click(env, page, "Cancel");
  reportStatus(page, "Ready");

  click(env, page, "Revision history");
  await env.reply(env.lastRequest(history), [summary]);
  await env.reply(env.lastRequest(revision), source);
  click(env, page, "Restore revision #2");
  await env.reply(env.lastRequest(`${revision}/restore`), { error: "changed" }, 409);
  assert.ok(page.find((node) => node.props.role === "alert"));
  assert.ok(control(page, "Restore revision #2").props.disabled);
  reportStatus(page, "Ready");
  assert.equal(editor(page).value, ready.markdown);
  click(env, page, "Cancel");
  assert.ok(control(page, "Save").props.disabled);
});

test("history retries a temporary failure but requires reopening if another tab saved a new head", async (t) => {
  const { env, page } = await setup(t);
  const old = { ...metadata, revision: 3, status: "ready", markdown: "# Проверено\n" };
  const newer = { ...old, revision: 4, status: "draft", markdown: "# Новая редакция\n" };
  const formerHead = { id: 33, report_id: 12, company_id: A.id, revision: old.revision };
  const history = `${detail}/revisions`;
  click(env, page, "Open report #12");
  await env.reply(env.lastRequest(detail), old);
  click(env, page, "Revision history");
  await env.reply(env.lastRequest(history), { error: "temporarily unavailable" }, 503);
  click(env, page, "Reload");

  // If revision 3 appears in the list of past revisions, it is no longer the current text.
  await env.reply(env.lastRequest(history), [formerHead]);
  assert.ok(page.find((node) => node.props.role === "alert"));
  assert.equal(
    page.find((node) => node.props.children === "Reload" || node.props.children === "Restore revision #3"),
    undefined,
  );
  click(env, page, "Cancel");
  assert.ok(control(page, "Save").props.disabled);
  assert.ok(control(page, "Revision history").props.disabled);
  assert.equal(editor(page).value, old.markdown);
  reportStatus(page, "Ready");

  assert.ok(control(page, "Refresh reports").props.disabled, "refreshing the list would not reopen the report text");

  click(env, page, "Open report #12");
  await env.reply(env.lastRequest(detail), newer);
  assert.equal(editor(page).value, newer.markdown);
  reportStatus(page, "Draft");
  click(env, page, "Revision history");
  await env.reply(env.lastRequest(history), [formerHead]);
  await env.reply(env.lastRequest(`${history}/${formerHead.id}`), { ...formerHead, markdown: old.markdown });
  assert.ok(!control(page, "Restore revision #3").props.disabled);
  assert.ok(env.calls.every(({ method }) => method === "GET"));
});
