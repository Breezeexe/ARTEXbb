// Run with Playwright available to Node and a local, non-mock Next dev server
// or static build: ARTEX_TEST_URL=http://127.0.0.1:18975 node --test scripts/settings-browser.mjs
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { after, before, test } from "node:test";

const { chromium } = createRequire(import.meta.url)("playwright");
const base = new URL(process.env.ARTEX_TEST_URL ?? "http://127.0.0.1:18975");
assert.ok(["localhost", "127.0.0.1", "[::1]"].includes(base.hostname));

let browser;
before(async () => {
  browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
});
after(() => browser?.close());

async function openSettings(t, rejectSave = () => false, initialSettings = {}) {
  const page = await browser.newPage({ locale: "en-US", viewport: { width: 1440, height: 980 } });
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  t.after(async () => {
    await page.close();
    assert.deepEqual(errors, []);
  });
  await page.context().addCookies([{ name: "artex_token", value: "1", url: base.origin }]);
  await page.addInitScript(() => localStorage.setItem("artex_token", "x.eyJzdWIiOiJmaXh0dXJlIn0.x"));
  const fixtures = {
    "/api/me": { id: 1, username: "fixture" },
    "/api/settings": { workers: 3, ...initialSettings },
    "/api/settings/noise": { profile: "off", hosts: [] },
    "/api/settings/dnslog": { enabled: false, server: "", domain: "", token_set: false },
    "/api/settings/ssrf-verification": { url: "" },
    "/api/proxy-pool": { entries: [{ id: 1, label: "Fixture", enabled: false, active: false, last_check_at: null }] },
    "/api/companies": [],
  };
  await page.route("**/*", (route) => {
    const url = new URL(route.request().url());
    if (url.origin !== base.origin) return route.abort();
    if (!url.pathname.startsWith("/api/")) return route.continue();
    if (url.pathname === "/api/settings" && route.request().method() === "PUT") {
      const patch = route.request().postDataJSON();
      if (rejectSave(patch)) return route.fulfill({ status: 503, json: { error: "Settings are read-only" } });
      Object.assign(fixtures[url.pathname], patch);
      if (patch.noise_profile) fixtures["/api/settings/noise"].profile = patch.noise_profile;
    } else if (url.pathname === "/api/proxy-pool/1" && route.request().method() === "PATCH") {
      const entry = fixtures["/api/proxy-pool"].entries[0];
      entry.enabled = route.request().postDataJSON().enabled;
      return route.fulfill({ json: entry });
    } else if (route.request().method() !== "GET") return route.abort();
    return route.fulfill({ json: fixtures[url.pathname] ?? {} });
  });
  await page.goto(new URL("/system/settings/", base).href, { waitUntil: "domcontentloaded", timeout: 90000 });
  await page.getByRole("heading", { name: "System settings" }).waitFor();
  page.setDefaultTimeout(5000);
  return page;
}

test("Preferences keeps a rejected choice, retries and restores it on reload", async (t) => {
  const page = await openSettings(t);
  const dialog = page.getByRole("dialog", { name: "Preferences" });
  async function openPreferences() {
    await page.getByRole("button", { name: "fixture" }).click();
    await page.getByRole("menuitem", { name: "Preferences" }).click();
    await dialog.waitFor();
  }
  await openPreferences();
  await page.evaluate(() => {
    const cookie = Object.getOwnPropertyDescriptor(Document.prototype, "cookie");
    Object.defineProperty(document, "cookie", {
      configurable: true,
      get: cookie.get,
      set() {
        /* Simulate a browser silently refusing to persist cookies. */
      },
    });
  });
  const centered = dialog.getByRole("radio", { name: "Centered" });
  await centered.click();
  const error = dialog.getByRole("alert");
  await error.waitFor();
  assert.ok(await centered.isChecked());
  await page.evaluate(() => Reflect.deleteProperty(document, "cookie"));
  await dialog.getByRole("button", { name: "Retry" }).click();
  await error.waitFor({ state: "hidden" });
  await page.reload();
  await openPreferences();
  assert.ok(await centered.isChecked());
});

test("System Settings retains a failed edit through another save and persists the retry", async (t) => {
  let readOnly = true;
  const page = await openSettings(t, (patch) => "workers" in patch && readOnly);
  const workers = page.locator('[data-slot="card"]').filter({ hasText: "Work concurrency" });
  const count = workers.getByRole("spinbutton");
  const save = workers.getByRole("button", { name: "Save" });
  const error = workers.getByRole("alert");
  await count.fill("5");
  await save.click();
  await error.waitFor();
  assert.match(await error.innerText(), /Settings are read-only/);
  assert.equal(await count.inputValue(), "5");

  const python = page.locator('[data-slot="card"]').filter({ hasText: "Custom scripts · Python interpreter" });
  await python.getByRole("textbox").fill(" /example/python ");
  await python.getByRole("button", { name: "Save" }).click();
  await python.locator('input[value="/example/python"]').waitFor();
  assert.equal(await count.inputValue(), "5");
  assert.ok(await error.isVisible());

  readOnly = false;
  await save.click();
  await error.waitFor({ state: "hidden" });
  await page.reload();
  await workers.locator('input[value="5"]').waitFor();
  assert.equal(await python.getByRole("textbox").inputValue(), "/example/python");
});

test("the sidebar and command menu offer System Settings without retired sections", async (t) => {
  const page = await openSettings(t);
  const retired =
    /^(Logs|System logs|Storage|Storage usage|Disk usage|Notifications|Chat bot|Messenger integrations)$/i;
  const settings = page.getByRole("link", { name: "System Settings" });
  await settings.waitFor();
  assert.match(await settings.getAttribute("href"), /^\/system\/settings\/?$/);
  assert.deepEqual(await page.getByRole("link", { name: retired }).allTextContents(), []);
  await page.keyboard.press("Control+j");
  await page.getByRole("option", { name: "System Settings" }).waitFor();
  assert.deepEqual(await page.getByRole("option", { name: retired }).allTextContents(), []);
});

test("an autosaved switch keeps the rejected selection and can retry from its card", async (t) => {
  let readOnly = true;
  const page = await openSettings(t, () => readOnly);
  const card = page.locator('[data-slot="card"]').filter({ hasText: "Experimental features" });
  const toggle = card.getByRole("switch");
  await toggle.click();
  const error = card.getByRole("alert");
  await error.waitFor();
  assert.match(await error.innerText(), /Settings are read-only/);
  assert.ok(await toggle.isChecked());
  readOnly = false;
  await card.getByRole("button", { name: "Retry" }).click();
  await error.waitFor({ state: "hidden" });
  await page.reload();
  await card.getByRole("switch", { checked: true }).waitFor();
});

test("the browser-only send mode survives a storage error and retry", async (t) => {
  const page = await openSettings(t);
  const card = page.locator('[data-slot="card"]').filter({ hasText: "Chat input send key binding" });
  const control = card.getByRole("combobox");
  await page.evaluate(() => {
    const write = Storage.prototype.setItem;
    Storage.prototype.setItem = function (key, value) {
      if (key === "artex_chat_send_mode") throw new DOMException("storage unavailable");
      write.call(this, key, value);
    };
    window.restoreWrites = () => {
      Storage.prototype.setItem = write;
    };
  });
  await control.click();
  await page.getByRole("option", { name: /^Ctrl\+Enter/ }).click();
  const error = card.getByRole("alert");
  await error.waitFor();
  assert.match(await control.innerText(), /^Ctrl\+Enter/);
  assert.match(await error.innerText(), /Current config: Enter to send/);
  await page.evaluate(() => window.restoreWrites());
  await card.getByRole("button", { name: "Retry" }).click();
  await error.waitFor({ state: "hidden" });
  await page.reload();
  await control.filter({ hasText: "Ctrl+Enter" }).waitFor();
});

test("invalid settings show the reason in the form until corrected", async (t) => {
  const page = await openSettings(t);
  const card = page.locator('[data-slot="card"]').filter({ hasText: "Retention (days)" });
  const days = card.getByRole("spinbutton");
  const save = card.getByRole("button", { name: "Save" });
  await days.fill("-1");
  await save.click();
  const error = card.getByRole("alert");
  await error.waitFor();
  assert.match(await error.innerText(), /whole number of days/);
  assert.equal(await days.inputValue(), "-1");
  await days.fill("0");
  await save.click();
  await error.waitFor({ state: "hidden" });
});

test("a rejected write-only setting keeps its draft without echoing it in the error", async (t) => {
  const page = await openSettings(t);
  const card = page.locator('[data-slot="card"]').filter({ hasText: "Echo URL for checks" });
  const input = card.getByLabel("Echo URL for checks");
  const draft = "https://example.invalid/fixture-only";
  await page.route("**/api/settings", (route) => {
    if (route.request().method() !== "PUT") return route.fallback();
    return route.fulfill({ status: 403, json: { error: `Save denied for ${draft}` } });
  });
  await input.fill(draft);
  await card.getByRole("button", { name: "Save", exact: true }).click();
  const error = card.getByRole("alert");
  await error.waitFor();
  assert.equal(await input.inputValue(), draft);
  assert.match(await error.innerText(), /denied|403/i);
  assert.doesNotMatch(await page.locator("body").innerText(), /fixture-only/);
  const reason =
    "the proxy check URL must be an http:// or https:// URL with a host and no credentials, at most 2048 bytes";
  await page.route("**/api/settings", (route) =>
    route.request().method() === "PUT" ? route.fulfill({ status: 400, json: { error: reason } }) : route.fallback(),
  );
  await input.fill("not a URL");
  await card.getByRole("button", { name: "Save", exact: true }).click();
  await error.filter({ hasText: "with a host and no credentials" }).waitFor();
  assert.equal(await input.inputValue(), "not a URL");
});

test("failed dropdown changes retain the selected option and show the server reason", async (t) => {
  let readOnly = true;
  const page = await openSettings(t, () => readOnly);
  const card = page.locator('[data-slot="card"]').filter({ hasText: "Target noise" });
  const control = card.getByRole("combobox");
  await control.click();
  await page.getByRole("option", { name: "Quiet" }).click();
  const error = card.getByRole("alert");
  await error.waitFor();
  assert.match(await error.innerText(), /Settings are read-only/);
  assert.equal(await control.innerText(), "Quiet");
  readOnly = false;
  await card.getByRole("button", { name: "Retry" }).click();
  await error.waitFor({ state: "hidden" });
  await card.getByRole("combobox", { disabled: false }).waitFor();
  await page.reload();
  await control.filter({ hasText: "Quiet" }).waitFor();
});

test("failed row edits remain visible after the list refreshes", async (t) => {
  const page = await openSettings(t);
  const row = page.getByRole("listitem").filter({ has: page.getByRole("switch", { name: "Enable Fixture" }) });
  await page.route("**/api/proxy-pool/1", (route) => route.fulfill({ status: 403, json: { error: "Denied" } }), {
    times: 1,
  });
  const toggle = row.getByRole("switch");
  await toggle.click();
  const error = row.getByRole("alert");
  await error.waitFor();
  assert.match(await error.innerText(), /Denied/);
  assert.ok(await toggle.isChecked());
  await row.getByRole("button", { name: "Retry" }).click();
  await error.waitFor({ state: "hidden" });
  await page.reload();
  await row.getByRole("switch", { checked: true }).waitFor();
});

test("a failed parent change keeps the dependent form and its error visible", async (t) => {
  const page = await openSettings(t, () => true, { web_search_enabled: true, web_search_backend: "ddgs" });
  const card = page.locator('[data-slot="card"]').filter({ hasText: "Web search" });
  const source = card.getByRole("combobox");
  await source.click();
  await page.getByRole("option", { name: /Brave/ }).click();
  await card.getByRole("alert").waitFor();
  await card.getByRole("switch").click();
  await card.getByRole("switch", { checked: false, disabled: false }).waitFor();
  assert.ok(await source.isVisible());
  assert.match(await source.innerText(), /Brave/);
  assert.ok(await card.getByRole("button", { name: "Test search" }).isDisabled());
  assert.equal(await card.getByRole("button", { name: "Retry" }).count(), 2);
});

test("Retry respects the same save lock as a settings switch", async (t) => {
  const page = await openSettings(t, (patch) => "traffic_capture" in patch);
  const traffic = page
    .locator('[data-slot="card"]')
    .filter({ hasText: "Traffic capture" })
    .filter({
      has: page.getByRole("switch", { name: /recording|injection/ }),
    });
  const toggle = traffic.getByRole("switch");
  await toggle.click();
  const retry = traffic.getByRole("button", { name: "Retry" });
  await retry.waitFor();
  const python = page.locator('[data-slot="card"]').filter({ hasText: "Custom scripts · Python interpreter" });
  const write = Promise.withResolvers();
  await page.route("**/api/settings", async (route) => {
    if (route.request().method() === "PUT") await write.promise;
    await route.fallback();
  });
  try {
    await python.getByRole("textbox").fill("/example/python");
    await python.getByRole("button", { name: "Save" }).click();
    await traffic.getByRole("switch", { disabled: true }).waitFor();
    assert.ok(await retry.isDisabled());
  } finally {
    write.resolve();
  }
  await traffic.getByRole("button", { name: "Retry", disabled: false }).waitFor();
});

test("an older response cannot reset another form after a successful retry", async (t) => {
  const page = await openSettings(t, () => true);
  const card = page.locator('[data-slot="card"]').filter({ hasText: "Experimental features" });
  const toggle = card.getByRole("switch");
  await toggle.click();
  const retry = card.getByRole("button", { name: "Retry" });
  await retry.waitFor();
  const workers = page.locator('[data-slot="card"]').filter({ hasText: "Work concurrency" });
  const count = workers.getByRole("spinbutton");
  const pending = Promise.withResolvers();
  const settings = { workers: 3, noa_compaction: false };
  await page.route("**/api/settings", async (route) => {
    if (route.request().method() === "GET") return route.fulfill({ json: settings });
    if (route.request().method() !== "PUT") return route.abort();
    const patch = route.request().postDataJSON();
    Object.assign(settings, patch);
    const snapshot = { ...settings };
    if ("workers" in patch) await pending.promise;
    await route.fulfill({ json: snapshot });
  });
  await count.fill("4");
  await workers.getByRole("button", { name: "Save" }).click();
  try {
    await retry.click();
    // Both changes are pending in the UI. The older write hasn't returned yet.
    await card.getByRole("switch", { disabled: true }).waitFor();
    assert.equal(settings.noa_compaction, false);
  } finally {
    pending.resolve();
  }
  await workers.getByRole("spinbutton", { disabled: false }).waitFor();
  await card.getByRole("switch", { disabled: false }).waitFor();
  assert.equal(await count.inputValue(), "4");
  assert.ok(await toggle.isChecked());
  await page.reload();
  await card.getByRole("switch", { checked: true }).waitFor();
  assert.equal(await count.inputValue(), "4");
});
