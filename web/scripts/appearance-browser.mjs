// Serve web/out on 127.0.0.1:18964 (or set ARTEX_TEST_URL), then run with Playwright available to Node:
// node --test scripts/appearance-browser.mjs
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { after, before, test } from "node:test";

const { chromium } = createRequire(import.meta.url)("playwright");
const base = new URL(process.env.ARTEX_TEST_URL ?? "http://127.0.0.1:18964");
assert.ok(["localhost", "127.0.0.1", "[::1]"].includes(base.hostname));
const options = { baseURL: base.origin, locale: "ru-RU", colorScheme: "light" };
let browser;

before(async () => {
  browser = await chromium.launch({ executablePath: process.env.ARTEX_CHROMIUM });
});
after(async () => browser?.close());

async function checkAppearance(page) {
  const appearance = await page.evaluate(() => {
    const root = document.documentElement;
    // Sample the painted color in sRGB regardless of the CSS color notation.
    const ctx = document.createElement("canvas").getContext("2d");
    ctx.fillStyle = getComputedStyle(document.body).backgroundColor;
    ctx.fillRect(0, 0, 1, 1);
    return {
      locale: navigator.language,
      lang: root.lang,
      dir: root.dir,
      scheme: getComputedStyle(root).colorScheme,
      background: Array.from(ctx.getImageData(0, 0, 1, 1).data),
    };
  });
  assert.equal(appearance.locale, "ru-RU");
  assert.equal(appearance.lang, "en");
  assert.equal(appearance.dir, "ltr");
  assert.equal(appearance.scheme, "dark");
  const [r, g, b, a] = appearance.background;
  assert.ok(a === 255 && Math.max(r, g, b) < 128, `Expected a dark background, got ${appearance.background}`);
  return appearance.background;
}

test("the first paint is dark even before JavaScript runs", async (t) => {
  const page = await openApp(t, { javaScriptEnabled: false });
  await page.goto("/dashboard/");
  await checkAppearance(page);
});

const link = "https://example.test/guide?step=2&lang=ru#top";
const message = `Вопрос на русском\nВторая строка\n${link}`;
const source = `Правила программы\n\n[Описание](${link})`;
const ts = "2026-01-02T10:00:00Z";
const version = {
  company_id: 1,
  policy_version_id: 2,
  revision: 1,
  status: "draft",
  version_label: "Черновик",
  created_by: "fixture",
  created_at: ts,
  source_type: "text",
  content_sha256: "a".repeat(64),
  decisions: [],
};
const fixtures = {
  "/api/me": { id: 1, username: "fixture" },
  "/api/exploration/findings": [],
  "/api/tokens/conversations": [],
  "/api/companies": [{ id: 1, name: "Программа", scope: [], asset_count: 0 }],
  "/api/companies/1/policy-versions": [version],
  "/api/companies/1/policy-versions/2": { ...version, source_document: source, normalized_policy: {}, ambiguities: [] },
  "/api/settings": { workers: 3 },
  "/api/proxy-pool": { entries: [] },
  "/api/conversations": {
    conversations: [{ id: 1, agent_key: "assistant", title: "Заметки", created_at: ts, updated_at: ts }],
  },
  "/api/conversations/1/messages": {
    items: [
      { seq: 1, ts, kind: "user", worker: "mainagent", summary: "Вопрос" },
      { seq: 2, ts, kind: "result", worker: "mainagent", summary: "Ответ" },
    ],
    cursor: 2,
    running: false,
    hasMore: false,
  },
  "/api/conversations/1/messages/1": { detail: message },
  "/api/conversations/1/messages/2": { detail: `Ответ: [Справка](${link})` },
};

async function openApp(t, overrides) {
  const page = await browser.newPage({ ...options, ...overrides });
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  t.after(async () => {
    await page.close();
    assert.deepEqual(errors, []);
  });
  await page.context().addCookies([{ name: "artex_token", value: "1", url: base.origin }]);
  await page.addInitScript(() => localStorage.setItem("artex_token", "x.eyJzdWIiOiJmaXh0dXJlIn0.x"));
  await page.route("**/*", (route) => {
    const url = new URL(route.request().url());
    if (url.origin !== base.origin || route.request().method() !== "GET") return route.abort();
    if (!url.pathname.startsWith("/api/")) return route.continue();
    return route.fulfill({ json: fixtures[url.pathname] ?? {} });
  });
  page.setDefaultTimeout(5000);
  return page;
}

test("Dashboard, Programs, Chat and settings stay dark and English across OS changes and reloads", async (t) => {
  const page = await openApp(t);
  const pages = [
    ["/dashboard/", "heading", "Overview"],
    ["/function/programs/?company=1&policy=2", "heading", "Programs"],
    ["/chat/?c=1", "button", "New conversation"],
    ["/system/settings/", "heading", "System settings"],
  ];
  let background;
  for (const [path, role, name] of pages) {
    await page.context().clearCookies({ name: "theme_mode" });
    await page.goto(path);
    for (const reload of [false, true]) {
      if (reload) {
        await page.context().addCookies([{ name: "theme_mode", value: "system", url: base.origin }]);
        await page.reload();
      }
      await page.getByRole(role, { name, exact: true }).waitFor();
      background ??= await checkAppearance(page);
      for (const colorScheme of ["dark", "light"]) {
        await page.emulateMedia({ colorScheme });
        await page.waitForFunction(
          (scheme) => window.matchMedia(`(prefers-color-scheme: ${scheme})`).matches,
          colorScheme,
        );
        assert.deepEqual(await checkAppearance(page), background);
      }
      if (name === "Programs") assert.equal(await page.getByText(source, { exact: true }).innerText(), source);
      if (name === "New conversation") {
        assert.equal(await page.getByText(message, { exact: true }).innerText(), message);
        assert.equal(await page.getByRole("link", { name: "Справка" }).getAttribute("href"), link);
      }
    }
  }
});

test("Preferences keeps layout choices, not saved themes or language", async (t) => {
  const page = await openApp(t);
  await page.goto("/system/settings/");
  const heading = page.getByRole("heading", { name: "System settings" });
  await heading.waitFor();
  const background = await checkAppearance(page);
  await page.context().addCookies([
    { name: "theme_mode", value: "light", url: base.origin },
    { name: "theme_preset", value: "neon", url: base.origin },
    { name: "content_layout", value: "centered", url: base.origin },
  ]);
  await page.evaluate(() => {
    localStorage.setItem("artex.locale", "fr");
    localStorage.setItem("theme_mode", "light");
  });
  await page.reload();
  await heading.waitFor();
  assert.deepEqual(await checkAppearance(page), background);
  await page.getByRole("button", { name: "fixture" }).click();
  const preferences = page.getByRole("menuitem", { name: "Preferences" });
  await preferences.waitFor();
  const switches = /^(Theme Mode|Theme Preset|Light|Dark|System|Language)$/i;
  assert.equal(await page.getByRole("menu").getByText(switches).count(), 0);
  await preferences.click();
  const dialog = page.getByRole("dialog", { name: "Preferences" });
  await dialog.waitFor();
  assert.equal(await dialog.getByText(switches).count(), 0);
  assert.ok(await dialog.getByRole("radio", { name: "Centered" }).isChecked());
  await dialog.getByRole("button", { name: "Restore Defaults" }).click();
  assert.ok(await dialog.getByRole("radio", { name: "Full Width" }).isChecked());
  assert.deepEqual(await checkAppearance(page), background);
  await page.reload();
  await heading.waitFor();
  assert.deepEqual(await checkAppearance(page), background);
});
