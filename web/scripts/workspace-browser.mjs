// From web/, serve the static export locally:
// python3 -m http.server 18964 --bind 127.0.0.1 --directory out
// With Playwright and Chromium available: node --test scripts/workspace-browser.mjs
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { after, before, test } from "node:test";

const { chromium } = createRequire(import.meta.url)("playwright");
const base = new URL(process.env.ARTEX_TEST_URL ?? "http://127.0.0.1:18964");
assert.ok(["localhost", "127.0.0.1", "[::1]"].includes(base.hostname));

const programs = "/function/programs/";
const A = { id: 1, name: "Local program A", asset_count: 0, scope: [] };
const B = { id: 2, name: "Local program B", asset_count: 0, scope: [] };
const token = "workspace-fixture";
const policyPath = (program) => `/api/companies/${program.id}/policy-versions`;
const source = (program) => `Approved scope for ${program.name}.`;
const version = (program) => ({
  company_id: program.id,
  policy_version_id: program.id * 10,
  revision: 1,
  version_label: `Rules for ${program.name}`,
  source_type: "text",
  status: "approved",
  created_by: "Fixture operator",
  created_at: "2026-01-01T00:00:00Z",
  content_sha256: "0".repeat(64),
  decisions: [
    { status: "approved", actor_id: 1, reason: "Approved for the fixture", decided_at: "2026-01-02T00:00:00Z" },
  ],
});

let browser;
before(async () => {
  browser = await chromium.launch({ executablePath: process.env.ARTEX_CHROMIUM });
});
after(async () => browser?.close());

async function openWorkspace(t) {
  const context = await browser.newContext({ baseURL: base.origin, locale: "en-US" });
  context.setDefaultTimeout(7500);
  const page = await context.newPage();
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  t.after(async () => {
    await context.close();
    assert.deepEqual(errors, []);
  });
  let directory = [A, B];
  const policyReads = [];
  await context.route("**/*", (route) => {
    const request = route.request();
    const { origin, pathname } = new URL(request.url());
    if (origin !== base.origin) return route.abort();
    if (!pathname.startsWith("/api/")) return route.continue();
    if (pathname === "/api/auth/workspace" && request.method() === "POST") {
      return route.fulfill({ json: { token } });
    }
    if (request.headers().authorization !== `Bearer ${token}`) return route.fulfill({ status: 401 });
    if (pathname === "/api/me") {
      return route.fulfill({ json: { id: 1, username: "Fixture operator", auth_method: "local_workspace" } });
    }
    if (pathname === "/api/health") {
      return route.fulfill({
        json: { ok: true, service: "ARTEX", version: "0.0.0", isolation: { mode: "degraded", reason: "fixture" } },
      });
    }
    if (pathname === "/api/companies") return route.fulfill({ json: directory });
    for (const program of [A, B]) {
      const path = policyPath(program);
      if (pathname !== path && pathname !== `${path}/${version(program).policy_version_id}`) continue;
      policyReads.push(program.id);
      if (!directory.includes(program)) return route.fulfill({ status: 404 });
      const metadata = version(program);
      return route.fulfill({
        json:
          pathname === path
            ? [metadata]
            : { ...metadata, source_document: source(program), normalized_policy: {}, ambiguities: [] },
      });
    }
    return route.fulfill({ status: 503, json: { error: "No fixture data" } });
  });
  const picker = page.getByRole("combobox", { name: "Switch program" });
  const sidebar = page.getByRole("button", { name: "Switch program" });
  const rules = (program) => page.getByText(source(program), { exact: true }).and(page.locator("pre"));
  async function shows(program) {
    await rules(program).waitFor();
    await sidebar.getByText(program.name, { exact: true }).waitFor();
    assert.equal(await picker.inputValue(), String(program.id));
    assert.equal(new URL(page.url()).searchParams.get("company"), String(program.id));
    assert.equal(await rules(program === A ? B : A).count(), 0);
  }
  async function select(program) {
    await picker.selectOption(String(program.id));
    await shows(program);
  }
  return {
    page,
    picker,
    sidebar,
    rules,
    shows,
    select,
    policyReads,
    removeB: () => {
      directory = [A];
    },
  };
}

test("reopening Programs restores the last selected program after a reload", async (t) => {
  const { page, shows, select } = await openWorkspace(t);
  await page.goto(`${programs}?company=1`);
  await shows(A);
  await select(B);
  await page.reload();
  await shows(B);
  await page.goto(`${programs}?view=compact#keep`);
  await shows(B);
  const url = new URL(page.url());
  assert.equal(url.searchParams.get("view"), "compact");
  assert.equal(url.hash, "#keep");
});

test("an explicit program link wins over the saved selection and history restores the corresponding content", async (t) => {
  const { page, shows, select } = await openWorkspace(t);
  await page.goto(`${programs}?company=1`);
  await shows(A);
  await select(B);
  const direct = `${programs}?company=1&policy=10`;
  async function showsDirectLink() {
    await shows(A);
    const url = new URL(page.url());
    assert.equal(url.pathname + url.search, direct);
  }
  await page.goto(direct);
  await showsDirectLink();
  await page.goBack();
  await shows(B);
  await page.goForward();
  await showsDirectLink();
});

test("switching to B while the rules for A are loading never opens A's document", async (t) => {
  const { page, shows, select } = await openWorkspace(t);
  const path = `**${policyPath(A)}/${version(A).policy_version_id}`;
  const held = Promise.withResolvers();
  await page.route(path, async (route) => {
    await held.promise;
    await route.fallback();
  });
  const pending = page.waitForRequest(path);
  let settled;
  try {
    await page.goto(`${programs}?company=1`);
    const request = await pending;
    const predicate = (completed) => completed === request;
    settled = Promise.race([
      page.waitForEvent("requestfinished", { predicate }),
      page.waitForEvent("requestfailed", { predicate }),
    ]);
    await select(B);
  } finally {
    held.resolve();
  }
  await settled;
  await shows(B);
});

test("a missing last program leaves only accessible choices and no cached content", async (t) => {
  const { page, picker, sidebar, rules, shows, select, policyReads, removeB } = await openWorkspace(t);
  await page.goto(`${programs}?company=1`);
  await shows(A);
  await select(B);
  removeB();

  const before = policyReads.length;
  await page.goto(programs);
  await picker.locator('option[value="1"]').waitFor({ state: "attached" });
  await sidebar.getByText("All programs", { exact: true }).waitFor();
  assert.equal(await picker.inputValue(), "");
  assert.equal(await picker.locator('option[value="2"]').count(), 0);
  assert.equal(await rules(B).count(), 0);
  assert.equal(new URL(page.url()).searchParams.has("company"), false);
  await select(A);
  assert.ok(!policyReads.slice(before).includes(B.id), "no policy may be requested for an unavailable program");
});

test("Dashboard waits for a verified selection and returns to the list if it disappears", async (t) => {
  const { page, sidebar, picker, shows, removeB } = await openWorkspace(t);
  await page.goto(`${programs}?company=2`);
  await shows(B);
  const dashboard = page.getByRole("heading", { name: "Overview", exact: true });
  const held = Promise.withResolvers();
  await page.route("**/api/companies", async (route) => {
    await held.promise;
    await route.fallback();
  });
  const check = page.waitForRequest("**/api/companies");
  try {
    await page.goto("/dashboard/");
    await check;
    await page.getByRole("alert").filter({ hasText: "Agent isolation is degraded:" }).waitFor();
    const toggle = page.getByRole("button", { name: "Toggle Sidebar", exact: true }).and(page.locator("header button"));
    await toggle.waitFor();
    assert.equal(await toggle.isEnabled(), true);
    assert.equal(await sidebar.getByText(B.name, { exact: true }).count(), 0);
    assert.equal(await dashboard.count(), 0);
  } finally {
    held.resolve();
  }
  await dashboard.waitFor();
  await sidebar.getByText(B.name, { exact: true }).waitFor();

  removeB();
  await page.reload();
  await picker.locator('option[value="1"]').waitFor({ state: "attached" });
  assert.equal(await picker.inputValue(), "");
  assert.equal(await picker.locator('option[value="2"]').count(), 0);
  assert.equal(await dashboard.count(), 0);
});

test("a directory outage keeps mobile navigation and unrelated settings available", async (t) => {
  const { page, shows } = await openWorkspace(t);
  await page.goto(`${programs}?company=2`);
  await shows(B);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.route("**/api/companies", (route) => route.fulfill({ status: 503, json: {} }));
  await page.goto("/dashboard/");
  await page.getByText("Failed to load programs", { exact: true }).waitFor();
  await page.getByRole("alert").filter({ hasText: "Agent isolation is degraded:" }).waitFor();
  await page.getByRole("button", { name: "Toggle Sidebar", exact: true }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Switch program" }).waitFor();
  assert.equal(await page.getByText(B.name, { exact: true }).count(), 0);

  await page.goto("/system/settings/");
  await page.getByRole("heading", { name: "System settings" }).waitFor();
});

test("a confirmed removal survives a failed refresh during the Dashboard redirect", async (t) => {
  const { page, shows, picker } = await openWorkspace(t);
  await page.goto(`${programs}?company=2`);
  await shows(B);
  await page.route("**/api/companies", (route) =>
    new URL(page.url()).pathname === "/dashboard/"
      ? route.fulfill({ json: [A] })
      : route.fulfill({ status: 503, json: {} }),
  );
  await page.goto("/dashboard/");
  await page.getByRole("heading", { name: "Programs", exact: true }).waitFor();
  await page.getByRole("button", { name: "Reload", exact: true }).waitFor();
  await page.unroute("**/api/companies");
  await page.goto(programs);
  await picker.locator('option[value="2"]').waitFor({ state: "attached" });
  assert.equal(await picker.inputValue(), "");
  assert.equal(new URL(page.url()).searchParams.has("company"), false);
});
