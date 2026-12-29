// ARTEX_TEST_REPORT_BROWSER=1 go test ./server -run '^TestProgramReportRevisionBrowser$'
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { createRequire } from "node:module";
import { test } from "node:test";

const { chromium } = createRequire(import.meta.url)("playwright");
const base = new URL(process.env.ARTEX_TEST_URL);
assert.equal(base.hostname, "127.0.0.1");

test("compare, cancel and restore a Ready report, then reopen its exact Markdown and history", async (t) => {
  const browser = await chromium.launch({ executablePath: process.env.ARTEX_CHROMIUM });
  t.after(() => browser.close());
  const context = await browser.newContext({ baseURL: base.origin, locale: "en-US", serviceWorkers: "block" });
  context.setDefaultTimeout(15000);
  const external = [];
  await context.route("**/*", (route) => {
    const url = new URL(route.request().url());
    if (url.origin === base.origin) return route.continue();
    external.push(url.origin);
    return route.abort();
  });
  const page = await context.newPage();
  const button = (name) => page.getByRole("button", { name, exact: true });
  const editor = page.getByRole("textbox", { name: "Report text (Markdown)" });
  const history = page.getByRole("region", { name: "Revision history" });
  const from = history.getByRole("combobox", { name: "From revision" });
  const to = history.getByRole("combobox", { name: "To revision" });
  const status = (name) =>
    page
      .getByRole("status")
      .filter({ hasText: new RegExp(`^${name}$`) })
      .waitFor();
  const first = "# Отчёт\r\n\r\n[Первая](https://example.invalid/)  \r\n";
  const second = "Промежуточный текст\n";
  const third = "Проверенный текст\n";

  await page.goto("/function/programs/?company=1&report=1");
  await status("Draft");
  for (const text of [second, third]) {
    await editor.fill(text);
    await status("Unsaved changes");
    await button("Save").click();
    await status("Draft");
  }
  await button("Mark ready").click();
  await status("Ready");
  const input = page.getByLabel("Attach file", { exact: true });
  await input.and(page.locator(":enabled")).waitFor();
  await input.setInputFiles({ name: "notes.txt", mimeType: "text/plain", buffer: Buffer.from("Заметка") });
  await button("Download notes.txt").waitFor();

  await button("Revision history").click();
  await history.locator("del").filter({ hasText: "Промежуточный текст" }).waitFor();
  await history.locator("ins").filter({ hasText: "Проверенный текст" }).waitFor();
  await status("Ready");
  await history.getByRole("button", { name: "Cancel" }).click();
  await page.reload();
  await status("Ready");
  assert.equal(await editor.inputValue(), third);

  await button("Revision history").click();
  await from.selectOption("1");
  await history.locator("del").filter({ hasText: "Первая" }).waitFor();
  await button("Restore revision #1").click();
  await status("Draft");
  assert.equal(await editor.inputValue(), first.replaceAll("\r\n", "\n"));
  await page.goto("/function/programs/?company=1");
  await button("Program reports").click();
  await button("Open report #1").click();
  assert.equal(await page.getByRole("button", { name: /^Open report #/ }).count(), 1);
  await status("Draft");
  await button("Download notes.txt").waitFor();
  // The textarea normalizes line endings. Check the original bytes too.
  const pending = page.waitForEvent("download");
  await button("Download Markdown").click();
  assert.deepEqual(await readFile(await (await pending).path()), Buffer.from(first));
  await button("Revision history").click();
  await history.locator("del").filter({ hasText: "Проверенный текст" }).waitFor();
  await to.selectOption("2");
  await history.locator("ins").filter({ hasText: "Промежуточный текст" }).waitFor();
  assert.deepEqual(external, []);
});
