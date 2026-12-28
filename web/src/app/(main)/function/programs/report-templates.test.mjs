import { A, B, browser, fixture, picker, programs } from "./company-harness.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const templatesPath = (companyId) => `/api/companies/${companyId}/report-templates`;
const reportsPath = (companyId) => `/api/companies/${companyId}/reports`;
const defaults = (companyId) => ({
  company_id: companyId,
  revision: 0,
  selected: "universal",
  universal: "# Универсальный\n\n## Описание\n\n{{report}}",
  platform: "# HackerOne\n\n## Влияние\n\n{{report}}",
  custom: "",
});

async function setup(t, companyId = 1) {
  const env = fixture(t, { defer: ({ path }) => /\/report|\/policy-versions/.test(path) });
  env.visit(`${programs}?company=${companyId}`);
  const page = env.programsPage({ renderPolicies: true });
  function button(label) {
    return page.find((node) => node.props.children === label && typeof node.props.onClick === "function");
  }
  function click(label) {
    const control = button(label);
    assert.ok(control && !control.props.disabled, `expected enabled button: ${label}`);
    control.props.onClick();
    env.render();
  }
  const select = () => page.find((node) => node.type === "select" && node.props.name === "report-template");
  const field = () => page.find((node) => node.props.name === "custom-template");
  const preview = (value) => page.find((node) => node.props.text === value && node.props.allowLocalImages === false);
  function choose(value) {
    select().props.onChange({ currentTarget: { value } });
    env.render();
  }
  function edit(value) {
    field().props.onChange({ currentTarget: { value } });
    env.render();
  }
  await env.reply(env.lastRequest(), [A, B]);
  await env.reply(env.lastRequest(`/api/companies/${companyId}/policy-versions`), []);
  click("Program reports");
  await env.reply(env.lastRequest(reportsPath(companyId)), []);
  return { env, page, button, click, select, field, preview, choose, edit };
}

test("preview each report structure and cancel without saving or creating a report", async (t) => {
  const { env, button, click, select, preview, choose, edit } = await setup(t);
  const original = defaults(1);
  click("Report templates");
  await env.reply(env.lastRequest(templatesPath(1)), original);
  assert.equal(select().props.value, "universal");
  assert.ok(preview(original.universal));

  choose("platform");
  assert.ok(preview(original.platform));
  choose("custom");
  assert.ok(button("Save template settings").props.disabled);
  edit("# Собственный\n\n{{report}}");
  assert.ok(preview("# Собственный\n\n{{report}}"));
  click("Cancel");
  assert.equal(select(), undefined);
  assert.equal(env.calls.filter(({ method }) => method !== "GET").length, 0);
  assert.equal(button("New report"), undefined);
});

test("template updates are revision-bound and keep rejected text available for recovery", async (t) => {
  const { env, page, button, click, field, select, choose, edit, preview } = await setup(t);
  const original = defaults(1);
  click("Report templates");
  await env.reply(env.lastRequest(templatesPath(1)), original);
  choose("custom");
  edit("{{report}}\n\n{{report}}");
  assert.ok(button("Save template settings").props.disabled);
  const custom = "# Доказательства\n\n{{report}}";
  edit(custom);
  click("Save template settings");
  const save = env.lastRequest(templatesPath(1));
  assert.equal(save.method, "PUT");
  assert.deepEqual(JSON.parse(save.body), { selected: "custom", custom, expected_revision: 0 });
  await env.reply(save, { error: "changed" }, 409);
  assert.ok(page.find((node) => node.props.role === "alert"));
  assert.equal(field().props.value, custom);
  assert.ok(button("Save template settings").props.disabled);

  browser.confirm = () => false;
  t.after(() => Reflect.deleteProperty(browser, "confirm"));
  picker(page).props.onChange({ currentTarget: { value: "2" } });
  env.render();
  assert.equal(picker(page).props.value, 1);
  assert.equal(field().props.value, custom);

  click("Cancel");
  click("Report templates");
  const winner = { ...original, selected: "platform", revision: 1 };
  await env.reply(env.lastRequest(templatesPath(1)), winner);
  assert.equal(select().props.value, "platform");
  assert.ok(preview(winner.platform));
  choose("custom");
  edit(custom);
  click("Save template settings");
  const retry = env.lastRequest(templatesPath(1));
  assert.deepEqual(JSON.parse(retry.body), { selected: "custom", custom, expected_revision: 1 });
  await env.reply(retry, { ...winner, selected: "custom", custom, revision: 2 });
  assert.equal(select(), undefined);

  click("Refresh reports");
  const refresh = env.lastRequest(reportsPath(1));
  assert.equal(refresh.method, "GET");
  const report = { id: 8, company_id: 1, revision: 1, status: "draft" };
  await env.reply(refresh, [report]);
  click("Open report #8");
  const markdown = "# Сохранённый текст агента";
  await env.reply(env.lastRequest(`${reportsPath(1)}/8`), { ...report, markdown });
  assert.equal(page.find((node) => node.props.name === "markdown").props.value, markdown);
  assert.deepEqual(
    env.calls.filter(({ method }) => method !== "GET").map(({ path }) => path),
    [templatesPath(1), templatesPath(1)],
  );
});

test("a delayed or mismatched template response never displays another program’s text", async (t) => {
  const { env, click, select, preview } = await setup(t);
  click("Report templates");
  const pending = env.lastRequest(templatesPath(1));
  env.visit(`${programs}?company=2`);
  await env.reply(env.lastRequest(), [A, B]);
  await env.reply(env.lastRequest("/api/companies/2/policy-versions"), []);
  click("Program reports");
  await env.reply(env.lastRequest(reportsPath(2)), []);
  assert.ok(pending.signal.aborted);
  const privateTemplate = { ...defaults(1), revision: 1, selected: "custom", custom: "# Только для программы A" };
  await env.reply(pending, privateTemplate);
  assert.equal(select(), undefined);

  click("Report templates");
  await env.reply(env.lastRequest(templatesPath(2)), privateTemplate);
  assert.equal(select(), undefined);
  assert.equal(preview(privateTemplate.custom), undefined);
  click("Report templates");
  const other = defaults(2);
  await env.reply(env.lastRequest(templatesPath(2)), other);
  assert.equal(select().props.value, "universal");
  assert.ok(preview(other.universal));
  assert.equal(preview(privateTemplate.custom), undefined);
});

test("undoing a template edit restores the exact saved line endings", async (t) => {
  const { env, button, click, edit, preview } = await setup(t);
  const original = "# Отчёт\r\n\r\n{{report}}\r\n";
  const displayed = "# Отчёт\n\n{{report}}\n";
  click("Report templates");
  await env.reply(env.lastRequest(templatesPath(1)), {
    ...defaults(1),
    selected: "custom",
    custom: original,
    revision: 1,
  });
  assert.ok(button("Save template settings").props.disabled);
  edit(`${displayed}Изменение`);
  assert.equal(button("Save template settings").props.disabled, false);
  // Undo restores the displayed value, which the textarea exposes with LF.
  edit(displayed);
  assert.ok(button("Save template settings").props.disabled);
  assert.ok(preview(original));
});

test("replacing a custom template preserves the clipboard line endings", async (t) => {
  const { env, click, field, edit } = await setup(t);
  const original = "# Отчёт\r\n\r\n{{report}}\r\n";
  click("Report templates");
  await env.reply(env.lastRequest(templatesPath(1)), {
    ...defaults(1),
    selected: "custom",
    custom: original,
    revision: 1,
  });
  const displayed = "# Отчёт\n\n{{report}}\n";
  const pasted = "# Доказательства\r\n\r{{report}}\n";
  field().props.onPaste?.({
    currentTarget: { value: displayed, selectionStart: 0, selectionEnd: displayed.length },
    clipboardData: { getData: () => pasted },
  });
  edit("# Доказательства\n\n{{report}}\n");
  click("Save template settings");
  assert.deepEqual(JSON.parse(env.lastRequest(templatesPath(1)).body), {
    selected: "custom",
    custom: pasted,
    expected_revision: 1,
  });
});

test("a full template paste may change only the saved line endings", async (t) => {
  const { env, click, field } = await setup(t);
  const original = "# Отчёт\r\n\r\n{{report}}\r\n";
  click("Report templates");
  await env.reply(env.lastRequest(templatesPath(1)), {
    ...defaults(1),
    selected: "custom",
    custom: original,
    revision: 1,
  });
  const displayed = "# Отчёт\n\n{{report}}\n";
  let prevented = false;
  field().props.onPaste?.({
    currentTarget: { value: displayed, selectionStart: 0, selectionEnd: displayed.length },
    clipboardData: { getData: () => displayed },
    preventDefault: () => {
      prevented = true;
    },
  });
  // An unchanged DOM value does not dispatch an input change.
  assert.ok(prevented);
  env.render();
  click("Save template settings");
  assert.deepEqual(JSON.parse(env.lastRequest(templatesPath(1)).body), {
    selected: "custom",
    custom: displayed,
    expected_revision: 1,
  });
});
