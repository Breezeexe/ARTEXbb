// ARTEX_TEST_DOCUMENTS_BROWSER=1 go test ./server -run '^TestProgramDocumentsBrowser$'
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { createRequire } from "node:module";
import { test } from "node:test";

const { chromium } = createRequire(import.meta.url)("playwright");
const base = new URL(process.env.ARTEX_TEST_URL);
assert.equal(base.hostname, "127.0.0.1");

test("local workspace keeps document identity, content and ownership across reloads without AI", async (t) => {
  const browser = await chromium.launch({ executablePath: process.env.ARTEX_CHROMIUM });
  t.after(() => browser.close());
  const context = await browser.newContext({ baseURL: base.origin, locale: "en-US", serviceWorkers: "block" });
  context.setDefaultTimeout(12000);
  const external = [];
  await context.route("**/*", (route) => {
    const url = new URL(route.request().url());
    if (url.origin === base.origin) return route.continue();
    external.push(url.origin);
    return route.abort();
  });

  const page = await context.newPage();
  const button = (name) => page.getByRole("button", { name, exact: true });
  const body = page.getByLabel("Markdown", { exact: true });
  const first = "# Заметки\n\n[Ссылка](https://example.invalid/a)  \n";
  const updated = `${first}Изменения.\n\n`;
  await page.goto("/function/programs/?company=1");
  await button("New document").click();
  await page.getByLabel("Title", { exact: true }).fill("Материалы");
  await body.fill(first);
  await button("Save").click();
  await page.waitForURL(/\?company=1&document=[1-9]\d*$/);
  const link = page.url();
  await page.reload();
  assert.equal(await body.inputValue(), first);

  const otherTab = await context.newPage();
  await otherTab.goto(link);
  const stale = otherTab.getByLabel("Markdown", { exact: true });
  assert.equal(await stale.inputValue(), first);
  await body.fill(updated);
  await button("Save").click();
  await page.getByText("Document saved.", { exact: true }).waitFor();

  await stale.fill("Несохранённая правка");
  await otherTab.getByRole("button", { name: "Save", exact: true }).click();
  await otherTab.getByRole("alert").filter({ hasText: "document has changed" }).waitFor();
  assert.equal(await stale.inputValue(), "Несохранённая правка");
  await otherTab.close();

  const file = page.waitForEvent("download");
  await button("Download Markdown").click();
  const download = await file;
  assert.match(download.suggestedFilename(), /\.md$/);
  assert.deepEqual(await readFile(await download.path()), Buffer.from(updated));
  await page.reload();
  assert.equal(page.url(), link);
  assert.equal(await body.inputValue(), updated);

  const title = page.getByLabel("Title", { exact: true });
  const third = "# Итог\n\n- Проверка\n- Третья редакция\n";
  await title.fill("Итог");
  await body.fill(third);
  await button("Save").click();
  await page.getByText("Document saved.", { exact: true }).waitFor();
  await button("Revision history").click();
  await page.locator("del").filter({ hasText: "Изменения." }).waitFor();
  await page.locator("ins").filter({ hasText: "Третья редакция" }).waitFor();
  const from = page.getByLabel("From revision");
  const to = page.getByLabel("To revision");
  await from.selectOption("1");
  await to.selectOption("2");
  await page.locator("ins").filter({ hasText: "Изменения." }).waitFor();
  page.once("dialog", (dialog) => dialog.dismiss());
  await button("Restore revision #1").click();
  assert.equal(await body.inputValue(), third);
  await page.reload();
  assert.equal(await body.inputValue(), third);

  await button("Revision history").click();
  assert.equal(await to.inputValue(), "3");
  await from.selectOption("1");
  page.once("dialog", (dialog) => dialog.accept());
  await button("Restore revision #1").click();
  await page.getByText("Document saved.", { exact: true }).waitFor();
  await page.reload();
  assert.equal(page.url(), link);
  assert.equal(await title.inputValue(), "Материалы");
  assert.equal(await body.inputValue(), first);
  await button("Revision history").click();
  assert.equal(await to.inputValue(), "4");
  await page.locator("del").filter({ hasText: "Третья редакция" }).waitFor();
  await from.selectOption("2");
  await page.locator("del").filter({ hasText: "Изменения." }).waitFor();

  const picker = page.getByRole("combobox", { name: "Switch program", exact: true });
  await picker.selectOption("2");
  await button("New document").click();
  await title.fill("Заметки B");
  await body.fill("Только программа B");
  await button("Save").click();
  await page.waitForURL(/\?company=2&document=[1-9]\d*$/);
  const linkB = page.url();
  assert.equal(await body.inputValue(), "Только программа B");
  await picker.selectOption("1");
  await page.waitForURL(link);
  assert.equal(await title.inputValue(), "Материалы");
  assert.equal(await body.inputValue(), first);
  await page.goBack();
  assert.equal(page.url(), linkB);
  assert.equal(await title.inputValue(), "Заметки B");
  assert.equal(await body.inputValue(), "Только программа B");

  await page.goto(link.replace("company=1", "company=2"));
  await page.getByText("Document not found in this program.", { exact: true }).waitFor();
  assert.equal(await body.count(), 0);
  assert.deepEqual(external, []);
});
