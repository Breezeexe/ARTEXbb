// ARTEX_TEST_REPORT_BROWSER=1 go test ./server -run '^TestProgramReportFilesBrowser$'
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { createRequire } from "node:module";
import { test } from "node:test";

const { chromium } = createRequire(import.meta.url)("playwright");
const base = new URL(process.env.ARTEX_TEST_URL);
assert.equal(base.hostname, "127.0.0.1");

test("copy saved Markdown and download three independent files from the same local report", async (t) => {
  const browser = await chromium.launch({ executablePath: process.env.ARTEX_CHROMIUM });
  t.after(() => browser.close());
  const context = await browser.newContext({ baseURL: base.origin, locale: "en-US", serviceWorkers: "block" });
  context.setDefaultTimeout(15000);
  await context.grantPermissions(["clipboard-read", "clipboard-write"], { origin: base.origin });
  const page = await context.newPage();
  const external = [];
  const downloads = [];
  page.on("download", (file) => downloads.push(file.suggestedFilename()));
  await context.route("**/*", (route) => {
    const url = new URL(route.request().url());
    if (url.origin === base.origin) return route.continue();
    external.push(url.origin);
    return route.abort();
  });

  const button = (name) => page.getByRole("button", { name, exact: true });
  const ready = () =>
    page
      .getByRole("status")
      .filter({ hasText: /^Ready$/ })
      .waitFor();
  const markdown = "# Отчёт\n\nТекст с пробелами.  \n";
  const picture = {
    name: "снимок.png",
    mimeType: "image/png",
    buffer: Buffer.from([137, 80, 78, 71, 13, 10, 26, 10, 0, 255]),
  };
  const notes = { name: "notes.txt", mimeType: "text/plain", buffer: Buffer.from("Текст\r\nс пробелами  \n") };
  async function attach(file) {
    const input = page.getByLabel("Attach file", { exact: true });
    await page.locator('input[type="file"]:enabled').and(input).waitFor();
    const response = page.waitForResponse((r) => r.request().method() === "POST" && r.url().endsWith("/attachments"));
    await input.setInputFiles(file);
    const uploaded = await response;
    assert.equal(uploaded.status(), 201);
    await button(`Download ${file.name}`).waitFor();
    return uploaded.json();
  }
  async function download(label, name, bytes) {
    const pending = page.waitForEvent("download");
    await button(label).click();
    const file = await pending;
    assert.equal(file.suggestedFilename(), name);
    assert.deepEqual(await readFile(await file.path()), bytes);
  }

  await page.goto("/function/programs/?company=1");
  await button("Program reports").click();
  await button("Open report #2").click();
  const foreign = await attach({
    name: "other.mp4",
    mimeType: "video/mp4",
    buffer: Buffer.from([0, 0, 0, 24, 102, 116, 121, 112]),
  });
  await button("Open report #1").click();
  await button("Mark ready").click();
  await ready();
  await attach(picture);
  await attach(notes);

  await page.reload();
  await button("Program reports").click();
  await button("Open report #1").click();
  await ready();
  await button(`Download ${notes.name}`).waitFor();
  assert.equal(await button("Download other.mp4").count(), 0);
  await button("Copy Markdown").click();
  await page.getByText("Markdown copied.", { exact: true }).waitFor();
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), markdown);
  await download("Download Markdown", "report-1.md", Buffer.from(markdown));
  for (const file of [picture, notes]) await download(`Download ${file.name}`, file.name, file.buffer);

  // Keep the open report and session but request the other report's file ID.
  await page.route(
    "**/reports/1/attachments/*",
    (route) => {
      const url = new URL(route.request().url());
      url.pathname = url.pathname.replace(/\/\d+$/, `/${foreign.id}`);
      return route.continue({ url: url.href });
    },
    { times: 1 },
  );
  const denied = page.waitForResponse((r) => r.url().includes("/attachments/") && r.status() === 404);
  await button(`Download ${picture.name}`).click();
  await denied;
  await page.getByRole("alert").filter({ hasText: "Report or attachment not found." }).waitFor();
  await ready();
  assert.equal(await page.getByLabel("Report text (Markdown)").inputValue(), markdown);

  // A Ready tab must not silently download another tab's newer draft.
  const second = await context.newPage();
  await second.goto("/function/programs/?company=1");
  await second.getByRole("button", { name: "Program reports", exact: true }).click();
  await second.getByRole("button", { name: "Open report #1", exact: true }).click();
  await second.getByLabel("Report text (Markdown)").fill("Новая редакция");
  await second.getByRole("button", { name: "Save", exact: true }).click();
  await second
    .getByRole("status")
    .filter({ hasText: /^Draft$/ })
    .waitFor();
  await second.close();
  await button("Download Markdown").click();
  await page.getByRole("alert").filter({ hasText: "The report changed." }).waitFor();
  await page.evaluate(() => navigator.clipboard.writeText("Не заменять"));
  const staleCopy = page.waitForResponse((response) => response.url().endsWith("/reports/1/download"));
  await button("Copy Markdown").click();
  await staleCopy;
  await page.getByRole("alert").filter({ hasText: "The report changed." }).waitFor();
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), "Не заменять");
  assert.equal(await page.getByLabel("Report text (Markdown)").inputValue(), markdown);
  assert.deepEqual(downloads, ["report-1.md", picture.name, notes.name]);
  assert.deepEqual(external, []);
});
