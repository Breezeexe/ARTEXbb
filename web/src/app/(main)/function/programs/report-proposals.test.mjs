import { A, B, fixture, programs } from "./company-harness.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const path = "/api/companies/1/reports/12";
const ready = { id: 12, company_id: A.id, status: "ready", revision: 3, markdown: "# Отчёт\r\nСтарый текст" };
const proposal = { id: "5fb95c07-f5c7-41e5-b45c-a21853262348", markdown: "# Отчёт\r\nНовый текст" };

async function openReview(t, edit = proposal, report = ready, fromList = false) {
  const env = fixture(t, { defer: ({ path }) => path.includes("/reports") || path.endsWith("/policy-versions") });
  env.visit(`${programs}?company=1${fromList ? "" : "&report=12"}`);
  const page = env.programsPage({ renderPolicies: true });
  await env.reply(env.lastRequest(), [A, B]);
  const editor = () => page.find((node) => node.props.name === "markdown").props;
  const button = (label) =>
    page.find((node) => node.props.children === label && typeof node.props.onClick === "function");
  function click(label) {
    const control = button(label);
    assert.ok(control && !control.props.disabled, `expected enabled control: ${label}`);
    control.props.onClick();
    env.render();
  }
  const status = (label) =>
    assert.ok(
      page.find((node) => node.props.role === "status" && node.props.children === label),
      label,
    );
  if (fromList) {
    await env.reply(env.lastRequest("/api/companies/1/policy-versions"), []);
    click("Program reports");
    await env.reply(env.lastRequest("/api/companies/1/reports"), [ready]);
    click("Open report #12");
  }
  await env.reply(env.lastRequest(path), { ...report, proposal: edit });
  return { env, page, editor, button, click, status };
}

test("review shows the proposed Markdown separately; rejecting keeps the original Ready", async (t) => {
  const { env, page, editor, button, click, status } = await openReview(t);
  assert.equal(button("Accept edit"), undefined);
  click("Review proposed edit");
  assert.ok(page.find((node) => node.type === "del"));
  assert.ok(page.find((node) => node.type === "ins"));
  assert.ok(page.find((node) => node.props.children === "Старый текст"));
  assert.ok(page.find((node) => node.props.children === "Новый текст"));
  assert.equal(editor().value, ready.markdown);
  status("Ready");
  assert.ok(env.calls.every(({ method }) => method === "GET"));
  click("Reject edit");
  const request = env.lastRequest(`${path}/proposal/reject`);
  assert.equal(request.method, "POST");
  assert.deepEqual(JSON.parse(request.body), { proposal_id: proposal.id, expected_revision: 3 });
  await env.reply(request, ready);
  assert.equal(button("Review proposed edit"), undefined);
  assert.equal(editor().value, ready.markdown);
  status("Ready");
});

test("manual input closes the comparison and accepting requires a new review after saving", async (t) => {
  const { env, page, editor, button, click, status } = await openReview(t);
  click("Review proposed edit");
  const manual = { ...ready, revision: 4, status: "draft", markdown: "# Отчёт\r\nРучная правка" };
  editor().onChange({ currentTarget: { value: manual.markdown } });
  env.render();
  status("Unsaved changes");
  assert.equal(button("Accept edit"), undefined);
  assert.equal(editor().value, manual.markdown);
  click("Save");
  const save = env.lastRequest(path);
  assert.deepEqual(JSON.parse(save.body), { markdown: manual.markdown, expected_revision: 3 });
  await env.reply(save, { ...manual, proposal });
  assert.equal(button("Accept edit"), undefined);
  click("Review proposed edit");
  assert.ok(page.find((node) => node.props.children === "Ручная правка"));
  click("Accept edit");
  const decision = env.lastRequest(`${path}/proposal/accept`);
  assert.deepEqual(JSON.parse(decision.body), { proposal_id: proposal.id, expected_revision: 4 });
  assert.equal(editor().readOnly, true);
  await env.reply(decision, { ...manual, revision: 5, markdown: proposal.markdown });
  assert.equal(editor().value, proposal.markdown);
  assert.equal(button("Review proposed edit"), undefined);
  status("Draft");
});

test("an identical proposed edit keeps the exact reviewed text Ready", async (t) => {
  const { env, page, editor, click, status } = await openReview(t, { ...proposal, markdown: ready.markdown });
  click("Review proposed edit");
  status("No differences.");
  assert.equal(
    page.find((node) => node.type === "ins" || node.type === "del"),
    undefined,
  );
  click("Accept edit");
  await env.reply(env.lastRequest(`${path}/proposal/accept`), ready);
  status("Ready");
  assert.equal(editor().value, ready.markdown);
});

test("a long comparison must reveal the final edits before the entire proposal can be accepted", async (t) => {
  const lines = (label) => Array.from({ length: 400 }, (_, n) => `Раздел ${n}\n${label} ${n}\n`).join("");
  const { page, button, click } = await openReview(
    t,
    { ...proposal, markdown: lines("Правка") },
    { ...ready, markdown: lines("Строка") },
  );
  click("Review proposed edit");
  const lastChange = () => page.find((node) => node.props.children === "Правка 399␊\n");
  assert.equal(lastChange(), undefined);
  assert.ok(button("Accept edit").props.disabled);
  click("Load more");
  assert.ok(lastChange());
  assert.ok(!button("Accept edit").props.disabled);
});

test("a stale decision cannot be retried over another edit", async (t) => {
  const { env, page, editor, button, click } = await openReview(t, proposal, ready, true);
  click("Review proposed edit");
  click("Accept edit");
  await env.reply(env.lastRequest(`${path}/proposal/accept`), { error: "changed" }, 409);
  assert.ok(page.find((node) => node.props.role === "alert"));
  assert.equal(editor().value, ready.markdown);
  assert.ok(button("Accept edit").props.disabled);
  assert.ok(button("Reject edit").props.disabled);
  assert.ok(button("Save").props.disabled);
  assert.ok(button("Refresh reports").props.disabled);
  click("Open report #12");
  await env.reply(env.lastRequest(path), { ...ready, status: "draft", revision: 4, markdown: "Новее", proposal });
  assert.equal(editor().value, "Новее");
  assert.equal(button("Accept edit"), undefined);
  click("Review proposed edit");
  assert.ok(!button("Accept edit").props.disabled);
});
