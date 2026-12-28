import { A, B, browser, fixture, picker, programs } from "./company-harness.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const reports = "/api/companies/1/reports";

async function openReports(t) {
  const env = fixture(t, { defer: ({ path }) => path.includes("/reports") || path.endsWith("/policy-versions") });
  env.visit(`${programs}?company=1`);
  const page = env.programsPage({ renderPolicies: true });
  function click(name) {
    const button = page.find((node) => node.props.children === name && typeof node.props.onClick === "function");
    assert.ok(button && !button.props.disabled, `expected enabled button: ${name}`);
    button.props.onClick();
    env.render();
  }
  const editor = () => page.find((node) => node.props.name === "markdown")?.props;
  await env.reply(env.lastRequest(), [A, B]);
  await env.reply(env.lastRequest("/api/companies/1/policy-versions"), []);
  click("Program reports");
  await env.reply(env.lastRequest(reports), []);
  return { env, page, click, editor };
}

test("a full paste retains mixed line endings through a failed create and a deliberate retry", async (t) => {
  const { env, page, click, editor } = await openReports(t);
  const original = "  # Заголовок\r\n\r- [Пример](https://example.invalid/)  \n- Строка\r\n";
  click("New report");
  const field = editor();
  field.onPaste?.({
    currentTarget: { selectionStart: 0, selectionEnd: 0, value: "" },
    clipboardData: { getData: () => original },
  });
  field.onChange({ currentTarget: { value: original.replace(/\r\n?/g, "\n") } });
  env.render();
  click("Save");
  const first = env.lastRequest(reports);
  assert.deepEqual(JSON.parse(first.body), { markdown: original });
  await env.reply(first, { error: "unavailable" }, 503);
  assert.ok(page.find((node) => node.props.role === "alert"));
  assert.equal(editor().value, original);
  click("Save");
  const retry = env.lastRequest(reports);
  assert.deepEqual(JSON.parse(retry.body), { markdown: original });
  await env.reply(retry, { id: 8, company_id: 1, revision: 1, status: "draft", markdown: original }, 201);
  assert.equal(
    page.find((node) => node.props.role === "alert"),
    undefined,
  );
  click("Open report #8");
  const reopened = env.lastRequest(`${reports}/8`);
  assert.equal(reopened.method, "GET");
  await env.reply(reopened, { id: 8, company_id: 1, revision: 1, status: "draft", markdown: original });
  assert.equal(editor().value, original);
});

test("declining a program switch keeps the failed draft with its original owner", async (t) => {
  const { env, page, click, editor } = await openReports(t);
  const text = "# Сохранить только в A";
  click("New report");
  editor().onChange({ currentTarget: { value: text } });
  env.render();
  click("Save");
  await env.reply(env.lastRequest(reports), {}, 503);
  browser.confirm = () => false;
  t.after(() => Reflect.deleteProperty(browser, "confirm"));
  picker(page).props.onChange({ currentTarget: { value: "2" } });
  env.render();
  assert.equal(picker(page).props.value, 1);
  assert.equal(editor().value, text);
  assert.ok(page.find((node) => node.props.role === "alert"));
});
