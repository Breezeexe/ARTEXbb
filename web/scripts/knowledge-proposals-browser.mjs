// ARTEX_TEST_KNOWLEDGE_BROWSER=1 go test ./server -run '^TestKnowledgeProposalsBrowser$'
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { json } from "node:stream/consumers";
import { test } from "node:test";

const { chromium } = createRequire(import.meta.url)("playwright");
const base = new URL(process.env.ARTEX_TEST_URL);
assert.equal(base.hostname, "127.0.0.1");

test("review new notes and edits across reloads, including a manual edit in another tab", async (t) => {
  const browser = await chromium.launch({ executablePath: process.env.ARTEX_CHROMIUM });
  t.after(() => browser.close());
  const context = await browser.newContext({ baseURL: base.origin, serviceWorkers: "block" });
  context.setDefaultTimeout(12000);
  const unexpected = [];
  await context.route("**/*", (route) => {
    const url = new URL(route.request().url());
    if (url.origin === base.origin && url.pathname !== "/api/note-image") return route.continue();
    unexpected.push(url.href);
    return route.abort();
  });
  const page = await context.newPage();
  const button = (parent, name) => parent.getByRole("button", { name, exact: true });
  const notes = page.getByRole("region", { name: "Notes", exact: true });
  const queue = page.getByRole("region", { name: "AI proposals" });
  const review = async (title) => {
    await button(page, "AI proposals").click();
    await button(queue, title).click();
    await button(queue, "Accept proposal").waitFor();
  };
  const reopen = async (title) => {
    await page.reload();
    await button(notes, title).waitFor();
  };
  await page.goto("/function/knowledge/");
  await button(notes, "Книга").waitFor();
  assert.equal(await notes.getByRole("button").count(), 1);
  await button(notes, "Книга").click();
  const prompt = page.waitForEvent("dialog");
  const deletion = button(page, "Delete note").click();
  const dialog = await prompt;
  const message = dialog.message();
  await dialog.dismiss();
  await deletion;
  assert.match(message, /reject.*pending edits/i);
  await review("Не добавлять");
  await button(queue, "Reject proposal").click();
  await button(queue, "Не добавлять").waitFor({ state: "detached" });
  await reopen("Книга");
  assert.equal(await notes.getByRole("button").count(), 1);
  await review("Чтение");
  assert.equal(await button(queue, "Не добавлять").count(), 0);
  await queue.getByText("https://example.invalid/book", { exact: true }).waitFor();
  assert.equal(await queue.locator("a, img").count(), 0);
  await button(queue, "Accept proposal").click();
  await button(notes, "Чтение").waitFor();
  await reopen("Чтение");
  // The download must exclude the rejected proposal and both pending edits.
  const pending = page.waitForEvent("download");
  await button(page, "Export JSON").click();
  const file = await pending;
  assert.deepEqual(await json(await file.createReadStream()), {
    version: 1,
    notes: [
      {
        title: "Чтение",
        tags: ["Книги"],
        content: "# 日本語\r\nТекст  \n",
        links: [{ url: "https://example.invalid/book", description: "Книга" }],
      },
      { title: "Книга", tags: [], content: "Оригинал", links: [] },
    ],
  });
  await review("Не заменять");
  await button(queue, "Reject proposal").click();
  await button(queue, "Не заменять").waitFor({ state: "detached" });
  await reopen("Книга");
  await review("Новый заголовок");
  await queue.getByText("Оригинал", { exact: true }).waitFor();
  await queue.getByText("Предложенный текст", { exact: true }).waitFor();

  const other = await context.newPage();
  await other.goto("/function/knowledge/");
  await button(other, "Книга").click();
  await button(other, "Edit note").click();
  await other.getByLabel("Content", { exact: true }).fill("Ручная правка");
  await button(other, "Save").click();
  await other.getByText("Ручная правка", { exact: true }).waitFor();
  await other.close();

  await button(queue, "Accept proposal").click();
  await queue.getByRole("alert").waitFor();
  assert.ok(await button(queue, "Accept proposal").isDisabled());
  await button(queue, "Reload comparison").click();
  await queue.getByText("Ручная правка", { exact: true }).waitFor();
  await button(queue, "Accept proposal").click();
  await button(notes, "Новый заголовок").waitFor();
  await reopen("Новый заголовок");
  assert.equal(await notes.getByRole("button").count(), 2);
  await button(notes, "Новый заголовок").click();
  await page.getByText("Предложенный текст", { exact: true }).waitFor();
  await button(page, "AI proposals").click();
  await queue.getByText("No pending proposals.").waitFor();
  assert.deepEqual(unexpected, []);
});
