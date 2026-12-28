import { A, assertStored, B, browser, fixture, item, picker, programs } from "./company-harness.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const first = { id: 17, company_id: A.id, title: "Заметки A", markdown: "Текст A", revision: 1 };
const second = { id: 29, company_id: B.id, title: "Заметки B", markdown: "Текст B", revision: 1 };
const pathA = "/api/programs/1/documents/17";
const pathB = "/api/programs/2/documents/29";

function workspace(t) {
  const env = fixture(t, { defer: ({ path }) => path.includes("/documents") || path.endsWith("/policy-versions") });
  env.visit(`${programs}?company=1&document=17`);
  const page = env.programsPage({ renderPolicies: true });
  const body = () => page.find((node) => node.props.name === "markdown")?.props.defaultValue;
  const confirm = () => env.reply(env.lastRequest(), [A, B]);
  function choose(program) {
    picker(page).props.onChange({ currentTarget: { value: String(program.id) } });
    env.render();
    assert.equal(body(), undefined, "a program switch must clear the editor before the directory arrives");
  }
  return { env, page, body, confirm, choose };
}

test("the page and sidebar reopen only the selected program's document; history keeps its own selection", async (t) => {
  const { env, page, body, confirm, choose } = workspace(t);
  await confirm();
  await env.reply(env.lastRequest(pathA), first);
  assert.equal(body(), first.markdown);
  choose(B);
  assert.equal(browser.location.search, "?company=2");
  await confirm();
  const { markdown: _, ...summary } = second;
  await env.reply(env.lastRequest("/api/programs/2/documents"), [summary]);
  page.find((node) => node.props.children === second.title).props.onClick();
  env.render();
  await env.reply(env.lastRequest(pathB), second);
  assert.equal(body(), second.markdown);

  choose(A);
  assert.equal(browser.location.search, "?company=1&document=17");
  await confirm();
  assert.equal(body(), undefined, "the remembered ID is not a cached document");
  await env.reply(env.lastRequest(pathA), { ...first, revision: 2, markdown: "Обновлённый A" });
  assert.equal(body(), "Обновлённый A");
  assertStored(A);

  const sidebar = env.sidebar();
  await confirm();
  item(sidebar, B).props.onSelect();
  env.render();
  assert.equal(browser.location.search, "?company=2&document=29");
  await confirm();
  await env.reply(env.lastRequest(pathB), second);
  assert.equal(body(), second.markdown);
  assertStored(B);

  env.visit(`${programs}?company=1&document=18`);
  await confirm();
  await env.reply(env.lastRequest("/api/programs/1/documents/18"), { ...first, id: 18, markdown: "Другой A" });
  assert.equal(body(), "Другой A");
  env.visit(`${programs}?company=1&document=17`);
  await env.reply(env.lastRequest(pathA), first);
  assert.equal(body(), first.markdown);
});
