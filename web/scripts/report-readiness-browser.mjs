// ARTEX_TEST_REPORT_BROWSER=1 go test ./server -run '^TestProgramReportReadinessBrowser$'
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { test } from "node:test";

const { chromium } = createRequire(import.meta.url)("playwright");
const base = new URL(process.env.ARTEX_TEST_URL);
assert.equal(base.hostname, "127.0.0.1");

test("only the reviewed text is Ready, and reopening a session never replays a decision", async (t) => {
  const browser = await chromium.launch({ executablePath: process.env.ARTEX_CHROMIUM });
  t.after(() => browser.close());
  const page = await browser.newPage({ baseURL: base.origin, locale: "en-US", serviceWorkers: "block" });
  page.setDefaultTimeout(12000);
  const external = [];
  await page.context().route("**/*", (route) => {
    const url = new URL(route.request().url());
    if (url.origin === base.origin) return route.continue();
    external.push(url.origin);
    return route.abort();
  });
  const button = (name) => page.getByRole("button", { name, exact: true });
  const editor = page.getByRole("textbox", { name: "Report text (Markdown)" });
  const status = (name) =>
    page
      .getByRole("status")
      .filter({ hasText: new RegExp(`^${name}$`) })
      .waitFor();
  const original = "# Наблюдения\n\nТекст для проверки.\n";
  await page.goto("/function/programs/");
  await page.getByRole("combobox", { name: "Switch program" }).selectOption({ label: "program A · #1" });
  await button("Program reports").click();
  const report = page.getByRole("button", { name: /^Open report #/ });
  await report.click();
  await status("Draft");
  assert.equal(await editor.inputValue(), original);
  const label = await report.innerText();
  await button("Mark ready").click();
  await status("Ready");
  const rules = page.getByRole("link", { name: "View rules at creation" });
  const originalHref = await rules.getAttribute("href");
  await button("Edit as new draft").click();
  const newSource = "Скоуп: Новый каталог";
  await page.getByRole("textbox", { name: "Source document" }).fill(newSource);
  assert.equal(await button("Create draft").isDisabled(), true);
  page.once("dialog", (dialog) => dialog.accept());
  await button("Parse rules").click();
  await page.getByRole("blockquote").filter({ hasText: newSource }).waitFor();
  await button("Create draft").click();
  await button("Approve policy").click();
  await page.getByRole("textbox", { name: "Decision reason (required)" }).fill("Проверено");
  await button("Confirm approval").click();
  await page.getByText("Current policy: revision #2", { exact: true }).waitFor();

  async function reopen() {
    await button("Program reports").click();
    await button(label).click();
    assert.equal(await report.count(), 1);
  }
  await page.reload();
  await reopen();
  await status("Ready");
  assert.equal(await editor.inputValue(), original);
  assert.equal(await rules.getAttribute("href"), originalHref);
  const opened = page.context().waitForEvent("page");
  await rules.click();
  const audit = await opened;
  await audit.getByRole("heading", { name: /Revision #1/ }).waitFor();
  await audit
    .locator("section")
    .filter({ has: audit.getByRole("heading", { name: "Source document", exact: true }) })
    .getByText("Исходные правила", { exact: true })
    .waitFor();
  await audit.getByText("Current policy: revision #2", { exact: true }).waitFor();
  await audit.close();
  const unchanged = page.waitForResponse(
    (response) => response.request().method() === "PUT" && /\/reports\/\d+$/.test(response.url()),
  );
  await button("Save").click();
  assert.equal((await (await unchanged).json()).status, "ready");
  await status("Ready");
  await editor.fill(`${original}Изменение`);
  await status("Unsaved changes");
  await button("Save").click();
  await status("Draft");

  // Exercise the real 401 response instead of simulating a successful decision.
  await page.route(
    `${base.origin}/api/companies/*/reports/*/ready`,
    (route) => route.continue({ headers: { "content-type": "application/json" } }),
    { times: 1 },
  );
  const rejected = page.waitForResponse((response) => response.url().endsWith("/ready"));
  await button("Mark ready").click();
  assert.equal((await rejected).status(), 401);
  await button("Retry").click();
  await reopen();
  await status("Draft");
  assert.equal(await editor.inputValue(), `${original}Изменение`);

  await page.getByRole("combobox", { name: "Switch program" }).selectOption({ label: "program B · #2" });
  await page.getByText("No policy is currently in effect.", { exact: true }).waitFor();
  await button("Program reports").click();
  const detail = page.waitForResponse((response) => /\/companies\/2\/reports\/\d+$/.test(response.url()));
  await report.click();
  assert.equal((await (await detail).json()).policy_version_id, null);
  await status("Draft");
  assert.equal(await editor.inputValue(), "# Отчёт Б\n");
  assert.equal(await rules.count(), 0);
  assert.deepEqual(external, []);
});
