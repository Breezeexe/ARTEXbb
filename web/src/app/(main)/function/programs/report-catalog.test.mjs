import { getToken } from "@/lib/auth";
import { programRoute, selectProgram } from "@/lib/program-route";
import { sidebarItems } from "@/navigation/sidebar/sidebar-items";

import { A, assertStored, B, browser, fixture, useCompanyStore } from "./company-harness.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const metadata = { id: 12, company_id: A.id, status: "draft", revision: 1 };
const other = { id: 33, company_id: B.id, status: "ready", revision: 2 };
const catalog = { programs: [A, B], reports: [other, metadata] };

function openCatalog(t) {
  const env = fixture(t, { defer: ({ path }) => path.includes("/reports") });
  useCompanyStore.getState().setCompany(A.id, A.name);
  const link = sidebarItems.flatMap((group) => group.items).find((item) => item.title === "Reports");
  assert.equal(link?.url, "/function/reports");
  env.visit(`${link.url}/`);
  const page = env.reportsPage();
  return { env, page };
}

test("Reports filters intersect locally, including an empty match; clearing preserves the active program", async (t) => {
  const { env, page } = openCatalog(t);
  await env.reply(env.lastRequest("/api/reports"), catalog);
  const select = (name, value) => {
    const field = page.find((node) => node.props["aria-label"] === name);
    assert.ok(field && !field.props.disabled, name);
    field.props.onChange({ currentTarget: { value } });
    env.render();
  };
  const visible = (...expected) => {
    for (const id of [12, 33]) {
      assert.equal(!!page.find((node) => node.props.children === `Open report #${id}`), expected.includes(id));
    }
  };
  visible(12, 33);
  assert.equal(
    page.find((node) => node.props.children === "New report"),
    undefined,
  );
  select("Program", "1");
  visible(12);
  select("Status", "ready");
  visible();
  assert.ok(page.find((node) => node.props.children === "No results found."));
  select("Program", "");
  visible(33);
  select("Program", "2");
  visible(33);
  select("Status", "draft");
  visible();
  page.find((node) => node.props.children === "Clear filters").props.onClick();
  env.render();
  visible(12, 33);
  assertStored(A);
  assert.deepEqual(
    env.calls.map(({ method, path }) => [method, path]),
    [["GET", "/api/reports"]],
  );
});

test("Reports opens the exact program editor, not the current sidebar program, and edits the original ID", async (t) => {
  const { env, page } = openCatalog(t);
  await env.reply(env.lastRequest("/api/reports"), catalog);
  const link = page.find((node) => node.props.children === "Open report #33");
  assert.equal(link.props.href, "/function/programs?company=2&report=33");
  page.unmount();
  env.visit(link.props.href);
  const program = env.programsPage({ renderPolicies: true });
  await env.reply(env.lastRequest(), [A, B]);
  const detail = "/api/companies/2/reports/33";
  const original = "# Заголовок\n\nТекст B";
  await env.reply(env.lastRequest(detail), { ...other, markdown: original });
  const field = program.find((node) => node.props.name === "markdown");
  assert.equal(field.props.value, original);
  const markdown = "# Заголовок\n\nИзменение B";
  field.props.onChange({ currentTarget: { value: markdown } });
  env.render();
  program.find((node) => node.props.children === "Save").props.onClick();
  const save = env.lastRequest(detail);
  assert.equal(save.method, "PUT");
  assert.deepEqual(JSON.parse(save.body), { markdown, expected_revision: 2 });
  await env.reply(save, { ...other, markdown, revision: 3, status: "draft" });
  assert.ok(program.find((node) => node.props.role === "status" && node.props.children === "Draft"));
  selectProgram(1);
  assert.equal(browser.location.search, "?company=1");
});

test("a report link needs an unambiguous owner, ID, and no competing document or policy", () => {
  for (const search of [
    "report=1",
    "company=2&report=",
    "company=2&report=0",
    "company=2&report=1&report=2",
    "company=2&report=9007199254740992",
    "company=2&report=1&document=4",
    "company=2&report=1&policy=3",
  ]) {
    assert.equal(programRoute(search), null, search);
  }
});

test("Reports rejects an unknown owner or duplicate identity instead of showing a partial list", async (t) => {
  const { env, page } = openCatalog(t);
  for (const bad of [
    { ...catalog, programs: [A] },
    { ...catalog, reports: [metadata, { ...other, id: 12 }] },
  ]) {
    await env.reply(env.lastRequest("/api/reports"), bad);
    assert.ok(page.find((node) => node.props.role === "alert"));
    assert.equal(
      page.find((node) => node.props.href),
      undefined,
    );
    page.find((node) => node.props.children === "Reload").props.onClick();
    env.render();
  }
  await env.reply(env.lastRequest("/api/reports"), catalog);
  assert.ok(page.find((node) => node.props.children === "Open report #12"));
});

test("a late response from another report in the same program cannot invalidate the new selection", async (t) => {
  const env = fixture(t, { defer: ({ path }) => path.includes("/reports") });
  env.visit("/function/programs?company=1&report=12");
  env.programsPage({ renderPolicies: true });
  await env.reply(env.lastRequest(), [A, B]);
  const session = getToken();
  const pending = env.lastRequest("/api/companies/1/reports/12");
  // The URL may change before the old editor is unmounted.
  browser.location.search = "?company=1&report=15";
  await env.reply(pending, {}, 401);
  assert.equal(getToken(), session);
});

test("returning to the same report before a render still retires the previous visit", async (t) => {
  const env = fixture(t, { defer: ({ path }) => path.includes("/reports") });
  env.visit("/function/programs?company=1&report=12");
  const page = env.programsPage({ renderPolicies: true });
  await env.reply(env.lastRequest(), [A, B]);
  const path = "/api/companies/1/reports/12";
  const first = env.lastRequest(path);
  for (const id of [15, 12]) {
    browser.location.search = `?company=1&report=${id}`;
    browser.dispatchEvent(new Event("popstate"));
  }
  assert.ok(first.signal.aborted);
  env.render();
  const reopened = env.lastRequest(path);
  assert.notEqual(first, reopened);
  await env.reply(reopened, { ...metadata, revision: 2, markdown: "Новая редакция" });
  await env.reply(first, { ...metadata, markdown: "Старая редакция" });
  assert.equal(page.find((node) => node.props.name === "markdown").props.value, "Новая редакция");
});
