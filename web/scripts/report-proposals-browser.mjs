// ARTEX_TEST_REPORT_BROWSER=1 go test ./server -run '^TestProgramReportProposalsBrowser$'
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { test } from "node:test";

const { chromium } = createRequire(import.meta.url)("playwright");
const base = new URL(process.env.ARTEX_TEST_URL);
assert.equal(base.hostname, "127.0.0.1");

test("proposed Markdown requires operator review and never overwrites newer text silently", async (t) => {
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

  function controls(page) {
    const button = (name) => page.getByRole("button", { name, exact: true });
    const editor = page.getByRole("textbox", { name: "Report text (Markdown)" });
    const status = (name) =>
      page
        .getByRole("status")
        .filter({ hasText: new RegExp(`^${name}$`) })
        .waitFor();
    const review = button("Review proposed edit");
    const accept = button("Accept edit");
    const reject = button("Reject edit");
    const text = async (state, markdown) => {
      await status(state);
      await page.waitForFunction(
        (value) => document.querySelector("textarea[name=markdown]")?.value === value,
        markdown,
      );
    };
    const list = async () => {
      await button("Program reports").click();
      const reports = page.getByRole("button", { name: /^Open report #\d+$/ });
      await reports.first().waitFor();
      return reports.allTextContents();
    };
    const open = async (label) => {
      await button(label).click();
      await editor.waitFor();
    };
    const differences = async (before, after) => {
      await page.locator("del").filter({ hasText: before }).waitFor();
      await page.locator("ins").filter({ hasText: after }).waitFor();
    };
    return { button, editor, review, accept, reject, text, list, open, differences };
  }

  const page = await context.newPage();
  const report = controls(page);
  const directory = "/function/programs/?company=1";
  await page.goto(directory);
  const labels = await report.list();
  assert.equal(labels.length, 3);
  // The program list orders the seeded reports newest first. Their IDs
  // need not be consecutive, so keep the actual labels for every reopen.
  const [identicalLabel, changedLabel, rejectedLabel] = labels;
  const reopen = async (label) => {
    await page.reload();
    assert.deepEqual(await report.list(), labels);
    await report.open(label);
  };
  await report.open(rejectedLabel);
  const preserved = "# Отчёт А\n\nТекст для сохранения.\n";
  await report.text("Ready", preserved);
  await report.review.click();
  await report.differences("Текст для сохранения.", "Отклонённая правка.");
  await report.text("Ready", preserved);
  await report.reject.click();
  await report.reject.waitFor({ state: "hidden" });
  await report.text("Ready", preserved);

  await reopen(rejectedLabel);
  await report.text("Ready", preserved);
  assert.ok(await report.review.isHidden(), "reopening a report does not restore a rejected edit");

  const identical = "# Отчёт В\n\nТекст без различий.\n";
  await report.open(identicalLabel);
  await report.text("Ready", identical);
  await report.review.click();
  await page.getByText("No differences.", { exact: true }).waitFor();
  await report.accept.click();
  await report.accept.waitFor({ state: "hidden" });
  await report.text("Ready", identical);

  await reopen(identicalLabel);
  await report.text("Ready", identical);
  assert.ok(await report.review.isHidden());

  const original = "# Отчёт Б\n\nТекст до правки.\n";
  const manual = "# Отчёт Б\n\nРучная правка.\n";
  const proposed = "# Отчёт Б\n\nПредложенная правка.\n";
  await report.open(changedLabel);
  await report.text("Ready", original);
  await report.review.click();
  await report.differences("Текст до правки.", "Предложенная правка.");

  const otherPage = await context.newPage();
  const other = controls(otherPage);
  await otherPage.goto(directory);
  assert.deepEqual(await other.list(), labels);
  await other.open(changedLabel);
  await other.review.click();
  await other.differences("Текст до правки.", "Предложенная правка.");
  await other.editor.fill(manual);
  await other.text("Unsaved changes", manual);
  assert.ok((await other.accept.isHidden()) || (await other.accept.isDisabled()));
  assert.ok((await other.review.isHidden()) || (await other.review.isDisabled()));
  await other.button("Save").click();
  await other.text("Draft", manual);
  assert.ok((await other.accept.isHidden()) || (await other.accept.isDisabled()));
  await otherPage.close();

  // The first tab's comparison still shows the old text. Its decision
  // must not replace the newer text saved through the second tab.
  await report.accept.click();
  await page
    .getByRole("alert")
    .filter({ hasText: /^The report changed\./ })
    .waitFor();
  await report.open(changedLabel);
  await report.text("Draft", manual);
  assert.ok((await report.accept.isHidden()) || (await report.accept.isDisabled()));
  await report.button("Mark ready").click();
  await report.text("Ready", manual);
  await report.review.click();
  await report.differences("Ручная правка.", "Предложенная правка.");
  await report.accept.click();
  await report.accept.waitFor({ state: "hidden" });
  await report.text("Draft", proposed);

  await reopen(changedLabel);
  await report.text("Draft", proposed);
  assert.ok(await report.review.isHidden());
  assert.deepEqual(external, []);
});
