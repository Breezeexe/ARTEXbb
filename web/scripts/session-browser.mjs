// From web/, serve the static export locally (same setup as appearance-browser.mjs):
// python3 -m http.server 18964 --bind 127.0.0.1 --directory out
// With Playwright available to Node: node --test scripts/session-browser.mjs
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { test } from "node:test";

const { chromium } = createRequire(import.meta.url)("playwright");
const base = new URL(process.env.ARTEX_TEST_URL ?? "http://127.0.0.1:18964");
assert.ok(["localhost", "127.0.0.1", "[::1]"].includes(base.hostname));

test("Dashboard waits for a verified session, retries an outage and notices sign-out in another tab", async (t) => {
  const browser = await chromium.launch({ executablePath: process.env.ARTEX_CHROMIUM });
  t.after(() => browser.close());
  const context = await browser.newContext({ baseURL: base.origin, locale: "en-US" });
  context.setDefaultTimeout(10_000);
  const page = await context.newPage();
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  const pending = Promise.withResolvers();
  const dataRequests = [];
  await context.route("**/*", (route) => {
    const url = new URL(route.request().url());
    if (url.origin !== base.origin) return route.abort();
    if (url.pathname === "/api/auth/status") return route.fulfill({ json: { initialized: true } });
    if (url.pathname === "/api/auth/login") return route.fulfill({ json: { token: "local-fixture" } });
    if (url.pathname === "/api/me")
      return route.fulfill({ json: { id: 1, username: "ARTEX", auth_method: "password" } });
    if (!url.pathname.startsWith("/api/")) return route.continue();
    dataRequests.push(url.pathname);
    return route.fulfill({ status: 503, json: { error: "No dashboard data" } });
  });
  await page.route(`${base.origin}/api/me`, (route) => pending.resolve(route), { times: 1 });

  await page.goto("/");
  await page.locator("#password").fill("fixture-password");
  await page.locator("#agree-terms").click();
  const check = page.waitForRequest("**/api/me");
  await page.locator("button[type=submit]").click();
  await check;
  const overview = page.getByRole("heading", { name: "Overview", exact: true });
  assert.equal(await overview.count(), 0);
  assert.deepEqual(dataRequests, []);
  await (await pending.promise).fulfill({ status: 503, json: { error: "Unavailable" } });
  const retry = page.getByRole("button", { name: "Retry" });
  await retry.waitFor();
  assert.equal(await overview.count(), 0);
  assert.deepEqual(dataRequests, []);

  await retry.click();
  await overview.waitFor();
  assert.match(new URL(page.url()).pathname, /^\/dashboard\/?$/);
  const other = await context.newPage();
  await other.goto("/logo.png");
  await other.evaluate(() => localStorage.removeItem("artex_token"));
  await page.bringToFront();
  await page.locator("#password").waitFor();
  assert.match(new URL(page.url()).pathname, /^\/login\/?$/);
  assert.equal(await overview.count(), 0);
  assert.deepEqual(errors, []);
});
