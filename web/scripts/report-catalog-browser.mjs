// ARTEX_TEST_REPORT_BROWSER=1 go test ./server -run '^TestProgramReportCatalogBrowser$'
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { test } from "node:test";

const { chromium } = createRequire(import.meta.url)("playwright");
const base = new URL(process.env.ARTEX_TEST_URL);
assert.equal(base.hostname, "127.0.0.1");

test("Reports and Programs reopen the same documents across edits and readiness changes", async (t) => {
  const browser = await chromium.launch({ executablePath: process.env.ARTEX_CHROMIUM });
  t.after(() => browser.close());
  const page = await browser.newPage({ baseURL: base.origin, locale: "en-US", serviceWorkers: "block" });
  page.setDefaultTimeout(15000);
  const changes = [];
  await page.route("**/*", (route) => {
    const request = route.request();
    const url = new URL(request.url());
    if (url.origin !== base.origin) return route.abort();
    if (url.pathname.includes("/reports") && request.method() !== "GET") {
      changes.push(`${request.method()} ${url.pathname}`);
    }
    return route.continue();
  });
  const button = (name) => page.getByRole("button", { name, exact: true });
  const link = (name) => page.getByRole("link", { name, exact: true });
  const editor = page.getByRole("textbox", { name: "Report text (Markdown)" });
  const program = page.getByRole("combobox", { name: "Program", exact: true });
  const status = page.getByRole("combobox", { name: "Status", exact: true });
  const visible = async (...ids) => {
    assert.deepEqual(
      await page.getByRole("link", { name: /^Open report #/ }).allTextContents(),
      ids.map((id) => `Open report #${id}`),
    );
  };
  const saved = (value) =>
    page
      .getByRole("status")
      .filter({ hasText: new RegExp(`^${value}$`) })
      .waitFor();

  await page.goto("/function/programs/?company=2");
  await button("Program reports").click();
  await button("Open report #2").click();
  assert.equal(await editor.inputValue(), "# Заголовок\n\nТекст B");
  await button("Mark ready").click();
  await saved("Ready");
  await link("Reports").click();
  await program.waitFor();
  await visible(2, 1);
  await program.selectOption("1");
  await visible(1);
  await status.selectOption("ready");
  await page.getByText("No results found.", { exact: true }).waitFor();
  await visible();
  await program.selectOption("");
  await visible(2);
  await program.selectOption("2");
  await visible(2);
  await button("Clear filters").click();
  await visible(2, 1);

  await link("Open report #2").click();
  await saved("Ready");
  assert.equal(await editor.inputValue(), "# Заголовок\n\nТекст B");
  const revised = "# Заголовок\n\nПравка B";
  await editor.fill(revised);
  await button("Save").click();
  await saved("Draft");
  await button("Cancel").click();
  await button("Program reports").click();
  await button("Open report #2").click();
  await saved("Draft");
  assert.equal(await editor.inputValue(), revised);

  await link("Reports").click();
  await status.selectOption("draft");
  await visible(2, 1);
  await link("Open report #1").click();
  assert.equal(await editor.inputValue(), "# Заголовок\n\nТекст A");
  assert.deepEqual(changes, ["POST /api/companies/2/reports/2/ready", "PUT /api/companies/2/reports/2"]);
});
