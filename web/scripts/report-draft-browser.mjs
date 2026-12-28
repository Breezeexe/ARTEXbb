// Run through ARTEX_TEST_REPORT_BROWSER=1 go test ./server -run '^TestReportDraftBrowser$'.
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { test } from "node:test";

const { chromium } = createRequire(import.meta.url)("playwright");
const base = new URL(process.env.ARTEX_TEST_URL);
assert.equal(base.hostname, "127.0.0.1");

const first = [
  "# Наблюдения",
  "",
  "Первый абзац.  ",
  "Вторая строка.",
  "",
  "- Первый пункт",
  "- Второй пункт",
  "",
  "[Ссылка](https://reference.invalid/report)",
  "",
  "![Внешнее изображение](https://reference.invalid/image.png)",
  "![Локальное изображение](/uploads/report-preview-probe.png)",
  "",
  '<button id="report-preview-html">Встроенная кнопка</button>',
  '<img src="https://reference.invalid/inline.png" alt="Встроенное изображение">',
  "",
].join("\n");

test("save, reopen and preview a local Draft without external requests", async (t) => {
  const browser = await chromium.launch({ executablePath: process.env.ARTEX_CHROMIUM });
  t.after(() => browser.close());
  const page = await browser.newPage({ baseURL: base.origin, locale: "en-US", serviceWorkers: "block" });
  page.setDefaultTimeout(7500);
  const previewRequests = [];
  const collection = "/api/companies/1/reports";
  const templates = "/api/companies/1/report-templates";
  let rejectNextEdit = true;
  await page.route("**/*", async (route) => {
    const request = route.request();
    const url = new URL(request.url());
    const method = request.method();
    const reportEdit = method === "PUT" && /^\/api\/companies\/1\/reports\/\d+$/.test(url.pathname);
    const saveTemplate = method === "PUT" && url.pathname === templates;
    const session = method === "POST" && url.pathname === "/api/auth/workspace";
    if (
      url.origin !== base.origin ||
      url.pathname === "/uploads/report-preview-probe.png" ||
      (method !== "GET" && !session && !saveTemplate && !reportEdit)
    ) {
      previewRequests.push(request.url());
      return route.abort();
    }
    if (rejectNextEdit && reportEdit) {
      rejectNextEdit = false;
      return route.fulfill({ status: 503, json: { error: "Report storage unavailable" } });
    }
    return route.continue();
  });

  const results = (method, path) =>
    page.waitForResponse(
      (response) => response.request().method() === method && new URL(response.url()).pathname === path,
    );
  const button = (name) => page.getByRole("button", { name, exact: true });
  const picker = page.getByRole("combobox", { name: "Switch program" });
  const panel = page.locator("section").filter({ has: button("Program reports") });
  const field = panel.getByRole("textbox", { name: /report text/i });

  await page.goto("/function/programs/");
  await picker.selectOption({ label: "program A · #1" });
  await button("Program reports").click();
  await button("Report templates").click();
  const choice = page.getByRole("combobox", { name: "Report template" });
  const custom = page.getByRole("textbox", { name: "Custom report template (Markdown)" });
  await page.getByRole("heading", { name: "Описание", exact: true }).waitFor();
  await choice.selectOption("platform");
  await page.getByRole("heading", { name: "Сводка", exact: true }).waitFor();
  await choice.selectOption("custom");
  const layout = "# Только для А\n\n{{report}}\n\n![вложение](https://reference.invalid/template.png)";
  await custom.fill(layout);
  await page.getByRole("heading", { name: "Только для А" }).waitFor();
  const saveSetting = results("PUT", templates);
  await button("Save template settings").click();
  assert.equal((await saveSetting).status(), 200);
  const openReport = page.getByRole("button", { name: /^Open report #/ });
  await openReport.click();
  const original = await field.inputValue();
  assert.ok(original.includes("Черновик агента") && original.includes("## Описание"));
  assert.ok(!original.includes("Только для А"));
  assert.equal(await button("New report").count(), 0);
  await field.fill(first);
  const heading = page.getByRole("heading", { name: "Наблюдения", exact: true });
  await heading.waitFor();
  await page.getByRole("listitem").filter({ hasText: "Первый пункт" }).waitFor();
  await page.locator("p").filter({ hasText: "Первый абзац." }).locator("br").waitFor({ state: "attached" });
  assert.equal(
    await page.getByRole("link", { name: "Ссылка", exact: true }).getAttribute("href"),
    "https://reference.invalid/report",
  );
  assert.equal(await page.locator("#report-preview-html").count(), 0);
  assert.equal(await page.getByRole("img", { name: /изображение/ }).count(), 0);
  assert.deepEqual(previewRequests, []);

  await button("Save").click();
  await panel.getByRole("alert").waitFor();
  assert.equal(await field.inputValue(), first);
  const savedResponse = page.waitForResponse(
    (response) => response.request().method() === "PUT" && response.url().includes(`${collection}/`),
  );
  await button("Save").click();
  const saved = await savedResponse;
  assert.equal(saved.status(), 200);
  const report = await saved.json();
  assert.equal(report.status, "draft");
  assert.equal(report.markdown, first);
  const detail = `${collection}/${report.id}`;
  rejectNextEdit = true;
  await page.reload();
  await button("Program reports").click();
  await button("Report templates").click();
  assert.equal(await choice.inputValue(), "custom");
  assert.equal(await custom.inputValue(), layout);
  await button("Cancel").click();
  await openReport.click();
  await heading.waitFor();
  assert.equal(await field.inputValue(), first);
  await page
    .getByRole("status")
    .filter({ hasText: /^Draft$/ })
    .waitFor();

  const changed = `${first}\nНесохранённое изменение.\n`;
  await field.fill(changed);
  const failedResponse = results("PUT", detail);
  await button("Save").click();
  assert.equal((await failedResponse).status(), 503);
  await panel.getByRole("alert").waitFor();
  await panel.getByRole("status").filter({ hasText: "Unsaved changes" }).waitFor();
  assert.equal(await field.inputValue(), changed);

  page.once("dialog", (dialog) => dialog.dismiss());
  await picker.selectOption({ label: "program B · #2" });
  assert.equal(await picker.inputValue(), "1");
  assert.equal(await field.inputValue(), changed);
  page.once("dialog", (dialog) => dialog.accept());
  await picker.selectOption({ label: "program B · #2" });
  await button("Program reports").click();
  await button("Report templates").click();
  assert.equal(await choice.inputValue(), "universal");
  await choice.selectOption("custom");
  assert.equal(await custom.inputValue(), "");
  await custom.fill("# Отменить");
  await button("Cancel").click();
  await button("Refresh reports").click();
  await page.getByText("No report yet", { exact: true }).waitFor();
  assert.equal(await openReport.count(), 0);
  assert.equal(await field.count(), 0);
  assert.equal(await heading.count(), 0);

  await picker.selectOption({ label: "program A · #1" });
  await button("Program reports").click();
  await openReport.click();
  await heading.waitFor();
  assert.equal(await field.inputValue(), first, "rejected edit must not change the stored Markdown");

  await field.fill(changed);
  const updatedResponse = results("PUT", detail);
  await button("Save").click();
  assert.equal((await updatedResponse).status(), 200);
  await button("Cancel").click();
  await field.waitFor({ state: "detached" });
  await openReport.click();
  await page.getByText("Несохранённое изменение.", { exact: true }).waitFor();
  assert.equal(await field.inputValue(), changed, "the same report must reopen with the saved edit");
  assert.deepEqual(previewRequests, [], "the preview attempted a network request");
});
