// Run through ARTEX_TEST_POLICY_BROWSER=1 go test ./server -run TestPolicyImportBrowser.
// The Go fixture serves web/out and the real API against an isolated database.
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { test } from "node:test";

const { chromium } = createRequire(import.meta.url)("playwright");
const base = new URL(process.env.ARTEX_TEST_URL);
assert.equal(base.hostname, "127.0.0.1");

test("preview local rules and reopen only the confirmed drafts", async (t) => {
  const browser = await chromium.launch({ executablePath: process.env.ARTEX_CHROMIUM });
  t.after(() => browser.close());
  const page = await browser.newPage({ baseURL: base.origin, locale: "en-US" });
  page.setDefaultTimeout(10000);
  const external = [];
  await page.route("**/*", (route) => {
    const url = new URL(route.request().url());
    if (url.origin === base.origin) return route.continue();
    external.push(url.origin);
    return route.abort();
  });
  const button = (name) => page.getByRole("button", { name, exact: true });
  const picker = page.getByRole("combobox", { name: "Switch program" });
  const section = (name) =>
    page
      .locator("section")
      .filter({ has: page.getByRole("heading", { name }) })
      .locator("pre");
  const preview = section("Extracted text");
  const source = section("Source document");
  const save = button("Save draft");
  const file = (name, buffer) =>
    page
      .getByLabel("Rules file")
      .setInputFiles({ name, mimeType: "application/octet-stream", buffer: Buffer.from(buffer) });

  // Produce a normal PDF with embedded fonts, without storing a test file.
  await page.setContent('<meta charset="utf-8"><h1>Правила</h1><p>Вторая строка</p>');
  const pdf = await page.pdf();
  const txt = "  Первая строка\r\n\r\nВторая строка\n";
  const md = '# Правила\n\n- Пункт\n<img src="https://example.invalid/image">\n';
  await page.goto("/function/programs/");
  const a = await picker.getByRole("option", { name: /program A/ }).getAttribute("value");
  const b = await picker.getByRole("option", { name: /program B/ }).getAttribute("value");
  await picker.selectOption(a);
  await page.getByRole("heading", { name: "Revision #1" }).waitFor();
  const original = await source.textContent();

  await t.test("cancel while the local preview response is still in flight", async () => {
    const pending = Promise.withResolvers();
    await page.route(
      `${base.origin}/api/companies/${a}/policy-versions/preview`,
      async (route) => {
        const response = await route.fetch();
        pending.resolve(() => route.fulfill({ response }));
      },
      { times: 1 },
    );
    await button("Import rules").click();
    await file("rules.md", md);
    const release = await pending.promise;
    assert.equal(await save.isDisabled(), true);
    await button("Cancel").click();
    await button("Import rules").click();
    await release();
    assert.equal(await preview.count(), 0);
    assert.equal(await save.isDisabled(), true);
    await button("Cancel").click();
  });

  await t.test("a bad replacement retires the preview; cancel creates no revision", async () => {
    await button("Import rules").click();
    await file("Правила.txt", txt);
    assert.equal(await preview.textContent(), txt);
    await file("broken.pdf", "%PDF-1.4\nbroken\n%%EOF");
    await page
      .getByRole("alert")
      .filter({ hasText: /unreadable/i })
      .waitFor();
    assert.equal(await preview.count(), 0);
    assert.equal(await save.isDisabled(), true);
    await file("Правила.txt", txt);
    assert.equal(await preview.textContent(), txt);
    await button("Cancel").click();
    await page.reload();
    assert.equal(await source.textContent(), original);
    assert.equal(await page.getByRole("button", { name: /Review draft/ }).count(), 0);
  });

  for (const [i, [name, content]] of [
    ["Правила.txt", txt],
    ["rules.md", md],
    ["rules.pdf", pdf],
  ].entries()) {
    await t.test(name, async () => {
      await button("Import rules").click();
      await file(name, content);
      const reviewed = await preview.textContent();
      if (content === pdf) assert.match(reviewed, /Правила\s*\n\s*Вторая строка/);
      else assert.equal(reviewed, content);
      await save.click();
      const heading = page.getByRole("heading", { name: `Revision #${i + 2}` });
      await heading.waitFor();
      await page.reload();
      await heading.waitFor();
      await page.getByText("Draft", { exact: true }).waitFor();
      assert.equal(await source.textContent(), reviewed);
      await button("Program policy").click();
      await page.getByRole("heading", { name: "Revision #1" }).waitFor();
      assert.equal(await source.textContent(), original);
    });
  }

  await t.test("switching programs discards an unsaved preview", async () => {
    await button("Import rules").click();
    await file("rules.md", md);
    assert.equal(await preview.textContent(), md);
    await picker.selectOption(b);
    await button("Create draft").waitFor();
    assert.equal(await preview.count(), 0);
    assert.equal(await page.getByText("Version history").count(), 0);
    await button("Import rules").click();
    assert.equal(await save.isDisabled(), true);
    assert.equal(await preview.count(), 0);
  });
  assert.deepEqual(external, []);
});
