// ARTEX_TEST_KNOWLEDGE_BROWSER=1 go test ./server -run '^TestKnowledgeBrowser$'
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { buffer } from "node:stream/consumers";
import { test } from "node:test";

const { chromium } = createRequire(import.meta.url)("playwright");
const base = new URL(process.env.ARTEX_TEST_URL);
assert.equal(base.hostname, "127.0.0.1");

test("one current note across programs, without requesting links or Markdown images", async (t) => {
  const browser = await chromium.launch({ executablePath: process.env.ARTEX_CHROMIUM });
  t.after(() => browser.close());
  const page = await browser.newPage({ baseURL: base.origin, locale: "en-US", serviceWorkers: "block" });
  page.setDefaultTimeout(15000);
  const unexpected = [];
  await page.route("**/*", (route) => {
    const url = new URL(route.request().url());
    if (url.origin !== base.origin || url.pathname === "/api/note-image") {
      unexpected.push(url.href);
      return route.abort();
    }
    return route.continue();
  });
  const button = (name) => page.getByRole("button", { name, exact: true });
  const field = (name) => page.getByLabel(name, { exact: true });
  const openKnowledge = async (id) => {
    await page.goto(`/function/programs/?company=${id}`);
    const program = page.getByRole("combobox", { name: "Switch program", exact: true });
    await page.locator(`select:has(option[value="${id}"]:checked)`).waitFor();
    assert.equal(await program.inputValue(), String(id));
    await page.getByRole("link", { name: "Knowledge base", exact: true }).click();
    await button("Другая запись").waitFor();
  };
  const address = "https://example.invalid/reference?lang=ru";
  const first = `# Пример\n\n![Внешнее](${address})\n![Локальное](/api/note-image)\n`;
  await page.goto("/function/knowledge/");
  await button("Другая запись").click();
  await page.getByText("Пример", { exact: true }).waitFor();
  await openKnowledge(1);
  await button("New note").click();
  await field("Title").fill("Литература");
  await page.getByRole("textbox", { name: "Tags", exact: true }).fill("Чтение, Статьи");
  await field("Content").fill(first);
  await button("Add link").click();
  await field("Link URL 1").fill(address);
  await field("Link description 1").fill("Справочник");
  await button("Save").click();
  await page.getByRole("link", { name: address }).waitFor();
  await page.getByText("Справочник", { exact: true }).waitFor();

  await openKnowledge(2);
  await field("Search notes").fill("пример");
  await field("Filter by tag").selectOption("Чтение");
  await button("Литература").waitFor();
  assert.equal(await button("Другая запись").count(), 0);
  await button("Литература").click();
  await button("Edit note").click();
  assert.equal(await field("Content").inputValue(), first);
  assert.equal(await field("Link URL 1").inputValue(), address);
  const updated = "**Итог**  \n\n日本語\n";
  await field("Content").fill(updated);
  await button("Save").click();
  await page.locator("strong").filter({ hasText: "Итог" }).waitFor();
  await page.reload();
  await button("Литература").click();
  await page.locator("strong").filter({ hasText: "Итог" }).waitFor();
  assert.equal(await page.getByText("Пример", { exact: true }).count(), 0);
  await button("Edit note").click();
  assert.equal(await field("Content").inputValue(), updated);
  await button("Cancel").click();

  async function downloadNotes() {
    const pending = page.waitForEvent("download");
    await button("Export JSON").click();
    const file = await pending;
    assert.equal(file.suggestedFilename(), "knowledge.json");
    return buffer(await file.createReadStream());
  }
  async function importNotes(bytes) {
    const pending = page.waitForEvent("filechooser");
    await button("Import JSON").click();
    page.once("dialog", (dialog) => dialog.accept());
    await (await pending).setFiles({ name: "knowledge.json", mimeType: "application/json", buffer: bytes });
  }

  await field("Filter by tag").selectOption("Чтение");
  await button("Другая запись").waitFor({ state: "detached" });
  const file = await downloadNotes();
  const notes = [
    {
      title: "Литература",
      tags: ["Чтение", "Статьи"],
      content: updated,
      links: [{ url: address, description: "Справочник" }],
    },
    { title: "Другая запись", tags: ["Работа"], content: "Пример", links: [] },
  ];
  assert.deepEqual(JSON.parse(file), { version: 1, notes });

  page.once("dialog", (dialog) => dialog.accept());
  await button("Delete note").click();
  await button("Delete note").waitFor({ state: "detached" });
  await page.reload();
  await button("Другая запись").waitFor();
  assert.equal(await button("Литература").count(), 0);
  await button("Другая запись").click();
  page.once("dialog", (dialog) => dialog.accept());
  await button("Delete note").click();
  await page.getByText("No notes yet.").waitFor();
  await importNotes(file);
  await button("Литература").click();
  await page.getByRole("link", { name: address }).waitFor();
  await page.getByText("Справочник", { exact: true }).waitFor();
  assert.deepEqual(JSON.parse(await downloadNotes()), { version: 1, notes });

  await importNotes(Buffer.from('{"version":1,"notes":['));
  await page.getByRole("alert").filter({ hasText: /JSON/ }).waitFor();
  await importNotes(Buffer.from(JSON.stringify({ version: 1, notes: [notes[0], { ...notes[1], title: "" }] })));
  await page
    .getByRole("alert")
    .filter({ hasText: /Note 2/ })
    .waitFor();
  await page.reload();
  await button("Другая запись").waitFor();
  assert.deepEqual(JSON.parse(await downloadNotes()), { version: 1, notes });
  assert.deepEqual(unexpected, []);
});
