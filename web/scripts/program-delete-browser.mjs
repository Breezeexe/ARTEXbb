// ARTEX_TEST_DELETE_BROWSER=1 go test ./server -run '^TestProgramDeleteBrowser$'
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { test } from "node:test";

const { chromium } = createRequire(import.meta.url)("playwright");
const base = new URL(process.env.ARTEX_TEST_URL);
assert.equal(base.hostname, "127.0.0.1");

test("cancel, protected history, commit failure and confirmed program deletion", async (t) => {
  const browser = await chromium.launch({ executablePath: process.env.ARTEX_CHROMIUM });
  t.after(() => browser.close());
  const context = await browser.newContext({ baseURL: base.origin, locale: "en-US", serviceWorkers: "block" });
  context.setDefaultTimeout(12000);
  await context.route("**/*", (route) =>
    new URL(route.request().url()).origin === base.origin ? route.continue() : route.abort(),
  );
  const page = await context.newPage();
  const button = (name) => page.getByRole("button", { name, exact: true });
  const remove = (name) => button(`Delete program program ${name}`);
  const success = page.getByText("Program deleted", { exact: true });
  const manage = "/function/assets/?tab=company";
  const oldLink = "/function/programs/?company=1&document=1";
  async function checkDocument(url, text) {
    await page.goto(url);
    assert.equal(await page.getByLabel("Markdown", { exact: true }).inputValue(), text);
  }
  async function confirm(name, id, status) {
    await remove(name).click();
    await page.getByRole("alertdialog", { name: `Delete program · program ${name} · #${id}` }).waitFor();
    const response = page.waitForResponse(
      (r) => r.request().method() === "DELETE" && r.url().endsWith(`/api/companies/${id}`),
    );
    await button("Confirm delete").click();
    assert.equal((await response).status(), status);
    if (status !== 200) {
      await page
        .getByText(status === 409 ? /Delete failed: .*policy history/ : /Delete failed: .*unavailable/)
        .waitFor();
      assert.equal(await success.count(), 0);
      await remove("A").waitFor();
      await remove("B").waitFor();
    }
  }

  await checkDocument(oldLink, "Second A");
  await page.goto(manage);
  await remove("A").click();
  await page.getByRole("alertdialog", { name: "Delete program · program A · #1" }).waitFor();
  await button("Cancel").click();
  await checkDocument(oldLink, "Second A");

  await page.goto(manage);
  await confirm("B", 2, 409);
  await confirm("A", 1, 503);
  await checkDocument(oldLink, "Second A");
  await page.goto(manage);
  await confirm("A", 1, 200);
  await success.waitFor();
  await page.reload();
  await remove("B").waitFor();
  assert.equal(await remove("A").count(), 0);
  await page.goto(oldLink);
  await page.getByText("Program or policy version not found.", { exact: true }).waitFor();
  assert.equal(await page.getByLabel("Markdown", { exact: true }).count(), 0);
  await checkDocument("/function/programs/?company=2&document=2", "Second B");
});
