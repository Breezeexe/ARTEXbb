// ARTEX_TEST_CHAT_BROWSER=1 go test ./server -run '^TestProgramChatBrowser$'
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { test } from "node:test";

const { chromium } = createRequire(import.meta.url)("playwright");
const base = new URL(process.env.ARTEX_TEST_URL);
assert.equal(base.hostname, "127.0.0.1");

test("program Chat keeps the reply, history, draft and selected memory with their owners", async (t) => {
  const browser = await chromium.launch({ executablePath: process.env.ARTEX_CHROMIUM });
  t.after(() => browser.close());
  const context = await browser.newContext({ baseURL: base.origin, locale: "ru-RU", serviceWorkers: "block" });
  context.setDefaultTimeout(15000);
  const external = [];
  await context.route("**/*", (route) => {
    const url = new URL(route.request().url());
    if (url.origin === base.origin) return route.continue();
    external.push(url.origin);
    return route.abort();
  });

  const page = await context.newPage();
  const picker = page.getByRole("combobox", { name: "Switch program", exact: true });
  const button = (name) => page.getByRole("button", { name, exact: true });
  const message = page.getByRole("textbox", { name: "Message", exact: true });
  const history = page.getByRole("region", { name: "Conversation history" });
  const reply = (text) => history.getByText(text, { exact: true }).waitFor();
  const original = "Цвет Альфы — синий.\nВторая строка.";
  await page.goto("/function/programs/?company=1");
  const openChat = page
    .getByRole("heading", { name: "Programs", exact: true })
    .locator("..")
    .getByRole("link", { name: "Chat" });
  const link = await openChat.getAttribute("href");
  await openChat.click();
  await page.getByRole("heading", { name: "Chat", exact: true }).waitFor();
  await message.fill(original);
  assert.equal(await picker.inputValue(), "1");
  await page.getByRole("checkbox", { name: "Remember for this program" }).check();
  await button("Send").click();
  await reply("Запомнил цвет.");
  const list = page.getByRole("complementary", { name: "Conversations" });
  const left = await list.boundingBox();
  const right = await history.boundingBox();
  assert.ok(left.x + left.width <= right.x, "conversation list must be to the left of the transcript");

  const late = page.waitForResponse(
    (response) => response.request().method() === "POST" && /\/programs\/1\/chats\/\d+$/.test(response.url()),
  );
  await message.fill("Подожди ответа");
  await button("Send").click();
  await page.getByText("Waiting for a reply in this program…").waitFor();
  await picker.selectOption("2");
  assert.equal(await message.inputValue(), "");
  assert.doesNotMatch(await page.locator("body").innerText(), /Альфы|синий|Подожди/);
  await message.fill("Только Бета");
  await button("Send").click();
  await reply("Ответ Беты");
  assert.equal((await late).status(), 200);
  assert.doesNotMatch(await page.locator("body").innerText(), /Альфы|синий|Подожди/);

  // Another tab's most recent selection must not override a program link.
  const other = await context.newPage();
  const chatReads = [];
  other.on("request", (request) => {
    if (request.url().includes("/chats")) chatReads.push(new URL(request.url()).pathname);
  });
  await other.goto(link);
  await other.getByRole("region", { name: "Conversation history" }).getByText("Поздний ответ Альфы").waitFor();
  assert.ok(chatReads.every((path) => path.startsWith("/api/programs/1/chats")));
  await other.close();

  await message.fill("Черновик Беты");
  await page.goBack();
  await reply("Поздний ответ Альфы");
  assert.equal(await picker.inputValue(), "1");
  assert.equal(await message.inputValue(), "");
  assert.doesNotMatch(await page.locator("body").innerText(), /Бет[аы]/);
  await page.reload();
  await reply("Поздний ответ Альфы");
  assert.ok((await history.textContent()).includes(original));
  await button("New conversation").click();
  await message.fill("Какой цвет?");
  await button("Send").click();
  await reply("Синий.");
  assert.doesNotMatch(await history.textContent(), /Поздний ответ|Вторая строка/);
  await list.getByRole("button", { name: "Цвет Альфы — синий." }).click();
  await reply("Поздний ответ Альфы");
  assert.deepEqual(external, []);
});
