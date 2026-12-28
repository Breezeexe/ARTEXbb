import {
  A,
  active,
  assertStored,
  B,
  browser,
  fixture,
  item,
  localStorage,
  panel,
  picker,
  programs,
  useCompanyStore,
} from "./company-harness.mjs";
import assert from "node:assert/strict";
import test from "node:test";

async function reopen(env, path) {
  const saved = localStorage.getItem("artex-active-company");
  useCompanyStore.setState(useCompanyStore.getInitialState(), true);
  localStorage.setItem("artex-active-company", saved);
  env.visit(path);
  await useCompanyStore.persist.rehydrate();
}

test("reopening Programs restores the last selection only after confirmation, without adding history", async (t) => {
  const env = fixture(t);
  env.visit(`${programs}?company=1`);
  const page = env.programsPage();
  await env.reply(env.lastRequest(), [A, B]);
  picker(page).props.onChange({ currentTarget: { value: String(B.id) } });
  env.render();
  await env.reply(env.lastRequest(), [A, B]);
  assertStored(B);
  page.unmount();

  const push = t.mock.method(browser.history, "pushState");
  await reopen(env, `${programs}/?view=compact#keep`);
  assert.equal(active(), null);
  const reopened = env.programsPage();
  assert.equal(panel(reopened), undefined);
  const renamed = { ...B, name: "Renamed B" };
  await env.reply(env.lastRequest(), [A, renamed]);
  assert.equal(browser.location.search + browser.location.hash, "?view=compact&company=2#keep");
  assert.equal(push.mock.callCount(), 0);
  assert.equal(picker(reopened).props.value, B.id);
  assert.equal(panel(reopened).props.companyId, B.id);
  assertStored(renamed);
});

test("a missing preference leaves the available list unselected, even after the program returns", async (t) => {
  const env = fixture(t);
  useCompanyStore.getState().setCompany(B.id, B.name);
  await reopen(env, programs);
  const page = env.programsPage();
  await env.reply(env.lastRequest(), [A]);
  assertStored(null);
  assert.equal(picker(page).props.value, "");
  assert.equal(panel(page), undefined);
  assert.equal(browser.location.search, "");
  page.unmount();
  await reopen(env, programs);
  const next = env.programsPage();
  await env.reply(env.lastRequest(), [A, B]);
  assert.equal(picker(next).props.value, "");
  assert.equal(panel(next), undefined);
});

test("an explicit link during restoration wins; history and All programs do not replay the preference", async (t) => {
  const env = fixture(t);
  useCompanyStore.getState().setCompany(B.id, B.name);
  await reopen(env, programs);
  const page = env.programsPage();
  const late = env.lastRequest();
  env.visit(`${programs}?company=1&policy=9`);
  await env.reply(env.lastRequest(), [A, B]);
  await env.reply(late, [B]);
  assert.equal(panel(page).props.companyId, A.id);
  assert.equal(panel(page).props.policyId, 9);
  assertStored(A);
  env.visit(programs);
  await env.reply(env.lastRequest(), [A, B]);
  assertStored(null);
  assert.equal(panel(page), undefined);
  assert.equal(picker(page).props.value, "");
});

test("an ownerless policy link never borrows the saved program", async (t) => {
  const env = fixture(t);
  useCompanyStore.getState().setCompany(B.id, B.name);
  await reopen(env, `${programs}?policy=23`);
  const page = env.programsPage();
  await env.reply(env.lastRequest(), [A, B]);
  assertStored(null);
  assert.equal(browser.location.search, "?policy=23");
  assert.equal(panel(page), undefined);
});

test("a failed directory check cannot restore from an older response; retry can confirm the program", async (t) => {
  const env = fixture(t);
  useCompanyStore.getState().setCompany(B.id, B.name);
  await reopen(env, programs);
  const page = env.programsPage();
  const older = env.lastRequest();
  const sidebar = env.sidebar();
  await env.reply(env.lastRequest(), {}, 403);
  await env.reply(older, [A, B]);
  assert.equal(active(), null);
  assert.equal(browser.location.search, "");
  assert.equal(panel(page), undefined);
  assert.equal(picker(page), undefined);
  assert.equal(item(sidebar, B), undefined);
  page.find((node) => typeof node.props.retry === "function").props.retry();
  env.render();
  await env.reply(env.lastRequest(), [A, B]);
  assertStored(B);
  assert.equal(panel(page).props.companyId, B.id);
});

test("a denied directory cannot confirm an explicit link using a superseded response", async (t) => {
  const env = fixture(t);
  useCompanyStore.getState().setCompany(A.id, A.name);
  await reopen(env, `${programs}?company=2`);
  const page = env.programsPage();
  const older = env.lastRequest();
  const sidebar = env.sidebar();
  await env.reply(env.lastRequest(), {}, 403);
  await env.reply(older, [A, B]);
  assert.equal(active(), null);
  assert.equal(panel(page), undefined);
  assert.equal(item(sidebar, B), undefined);
  assert.equal(picker(page), undefined);
});

test("an interrupted deep link cannot overwrite the last confirmed workspace", async (t) => {
  const env = fixture(t);
  useCompanyStore.getState().setCompany(B.id, B.name);
  await reopen(env, `${programs}?company=1`);
  const page = env.programsPage();
  assert.equal(active(), null);
  await env.reply(env.lastRequest(), {}, 503);
  assert.equal(panel(page), undefined);
  assert.equal(active(), null);
  assert.equal(browser.location.search, "?company=1");
  page.unmount();

  await reopen(env, programs);
  const reopened = env.programsPage();
  await env.reply(env.lastRequest(), [A, B]);
  assert.equal(picker(reopened).props.value, B.id);
  assert.equal(panel(reopened).props.companyId, B.id);
  assertStored(B);
});

test("choosing All programs during restoration cancels the saved selection", async (t) => {
  const env = fixture(t);
  useCompanyStore.getState().setCompany(B.id, B.name);
  await reopen(env, programs);
  const page = env.programsPage();
  const sidebar = env.sidebar();
  sidebar.find((node) => node.props.value === "__all__ all programs").props.onSelect();
  env.render();
  await env.reply(env.lastRequest(), [A, B]);
  assertStored(null);
  assert.equal(panel(page), undefined);
  assert.equal(browser.location.search, "");
});

test("the restore check bypasses the browser's persisted HTTP cache", async (t) => {
  const env = fixture(t);
  useCompanyStore.getState().setCompany(B.id, B.name);
  await reopen(env, programs);
  env.programsPage();
  const request = globalThis.fetch.mock.calls.find((call) => call.arguments[0] === "/api/companies");
  assert.equal(request.arguments[1].cache, "no-store");
});

test("an unavailable deep link shows the list but keeps the last accessible choice for next launch", async (t) => {
  const env = fixture(t);
  useCompanyStore.getState().setCompany(B.id, B.name);
  await reopen(env, `${programs}?company=1`);
  const page = env.programsPage();
  await env.reply(env.lastRequest(), [B]);
  assert.equal(active(), null);
  assert.equal(panel(page), undefined);
  assert.equal(picker(page).props.value, "");
  assert.equal(browser.location.search, "");
  page.unmount();

  await reopen(env, programs);
  const reopened = env.programsPage();
  await env.reply(env.lastRequest(), [B]);
  assert.equal(panel(reopened)?.props.companyId, B.id);
  assertStored(B);
});
