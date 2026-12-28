// From web/, serve build:static on loopback and run with Playwright available:
// ARTEX_TEST_URL=http://127.0.0.1:18964 node --test scripts/create-program-browser.mjs
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { after, before, test } from "node:test";

const { chromium } = createRequire(import.meta.url)("playwright");
const base = new URL(process.env.ARTEX_TEST_URL ?? "http://127.0.0.1:18964");
assert.ok(["localhost", "127.0.0.1", "[::1]"].includes(base.hostname));
const name = "Программа C";
const rules = "  Первая строка\r\n\r\nhttps://example.invalid/rules\nstatus: approved\r";
const first = {
  company_id: 3,
  policy_version_id: 7,
  revision: 1,
  version_label: "",
  source_type: "manual",
  status: "draft",
  created_by: "user:1",
  created_at: "2026-01-02T00:00:00Z",
  content_sha256: "a".repeat(64),
  decisions: [],
};
let browser;
before(async () => {
  browser = await chromium.launch({ executablePath: process.env.ARTEX_CHROMIUM });
});
after(() => browser?.close());

async function openCreateProgram(t, { rejectCreate = false } = {}) {
  const page = await browser.newPage({ baseURL: base.origin, locale: "en-US" });
  page.setDefaultTimeout(7500);
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  t.after(async () => {
    await page.close();
    assert.deepEqual(errors, []);
  });
  const programs = [{ id: 1, name: "Program A", scope: [], asset_count: 0 }];
  let saved;
  await page.route("**/*", (route) => {
    const req = route.request();
    const { origin, pathname } = new URL(req.url());
    if (origin !== base.origin) return route.abort();
    if (!pathname.startsWith("/api/")) return route.continue();
    if (pathname === "/api/auth/workspace") return route.fulfill({ json: { token: "fixture-session" } });
    if (pathname === "/api/me") {
      return route.fulfill({ json: { id: 1, username: "fixture", auth_method: "local_workspace" } });
    }
    if (pathname === "/api/companies") return route.fulfill({ json: programs });
    if (pathname === "/api/programs" && req.method() === "POST") {
      if (rejectCreate || req.headers().authorization !== "Bearer fixture-session")
        return route.fulfill({ status: 401 });
      const input = req.postDataJSON();
      if (programs.some((p) => p.name === input.name)) return route.fulfill({ status: 409 });
      programs.push({ id: 3, name: input.name, scope: [], asset_count: 0 });
      saved = { ...first, source_document: input.source_document, normalized_policy: {}, ambiguities: [] };
      return route.fulfill({ status: 201, json: first });
    }
    if (pathname === "/api/companies/3/policy-versions") return route.fulfill({ json: saved ? [first] : [] });
    if (pathname === "/api/companies/3/policy-versions/7") {
      return saved ? route.fulfill({ json: saved }) : route.fulfill({ status: 404 });
    }
    return route.fulfill({ json: {} });
  });
  await page.goto("/function/programs/");
  await page.getByRole("link", { name: "Add program" }).click();
  // Use only fixture text, not the operator's system clipboard. A synthetic
  // paste doesn't perform the browser's default insertion, so apply it here.
  await page.getByLabel("Rules text").evaluate((field, text) => {
    const clipboardData = new DataTransfer();
    clipboardData.setData("text/plain", text);
    field.dispatchEvent(new ClipboardEvent("paste", { bubbles: true, clipboardData }));
    field.value = text;
    field.dispatchEvent(new InputEvent("input", { bubbles: true, inputType: "insertFromPaste" }));
  }, rules);
  return page;
}

test("correct a conflicting name, save once and reopen the same unapproved rules", async (t) => {
  const page = await openCreateProgram(t);
  const submit = page.getByRole("button", { name: "Create program" });
  await submit.click();
  await page.getByText("Enter a program name.").waitFor();
  await page.getByLabel("Program name").fill("Program A");
  await submit.click();
  await page.getByText("Program already exists; try a different name").waitFor();
  assert.equal(await page.getByLabel("Rules text").inputValue(), rules.replace(/\r\n?/g, "\n"));
  await page.getByLabel("Program name").fill(name);
  await submit.click();
  for (const reopen of [false, true]) {
    if (reopen) await page.reload();
    await page.getByRole("heading", { name: "Revision #1" }).waitFor();
    await page.getByText("Draft", { exact: true }).waitFor();
    const source = page.locator("section").filter({ has: page.getByRole("heading", { name: "Source document" }) });
    assert.equal(await source.locator("pre").textContent(), rules);
    assert.equal(await page.getByRole("option", { name: /Программа C/ }).count(), 1);
    assert.equal(await page.getByRole("combobox", { name: "Switch program" }).inputValue(), "3");
  }
});

test("an invalid session never displays a saved draft or an extra program", async (t) => {
  const page = await openCreateProgram(t, { rejectCreate: true });
  await page.getByLabel("Program name").fill(name);
  const denied = page.waitForResponse(
    (response) => response.url().endsWith("/api/programs") && response.status() === 401,
  );
  await page.getByRole("button", { name: "Create program" }).click();
  await denied;
  await page.getByRole("form", { name: "Create program" }).waitFor({ state: "hidden" });
  await page.goto("/function/programs/");
  await page.getByRole("option", { name: /Program A/ }).waitFor({ state: "attached" });
  assert.equal(await page.getByRole("option", { name: /Программа C/ }).count(), 0);
  assert.equal(await page.getByText(rules).count(), 0);
});
