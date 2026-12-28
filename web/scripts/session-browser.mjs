// From web/, serve the static export locally (same setup as appearance-browser.mjs):
// python3 -m http.server 18964 --bind 127.0.0.1 --directory out
// With Playwright and Chromium available: node --test scripts/session-browser.mjs
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { after, before, test } from "node:test";

const { chromium } = createRequire(import.meta.url)("playwright");
const base = new URL(process.env.ARTEX_TEST_URL ?? "http://127.0.0.1:18964");
assert.ok(["localhost", "127.0.0.1", "[::1]"].includes(base.hostname));

let browser;
before(async () => {
  browser = await chromium.launch({ executablePath: process.env.ARTEX_CHROMIUM });
});
after(async () => browser?.close());

async function openWorkspace(t, workspaceStatus = () => 200) {
  const context = await browser.newContext({ baseURL: base.origin, locale: "en-US" });
  context.setDefaultTimeout(7500);
  const page = await context.newPage();
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  t.after(async () => {
    await context.close();
    assert.deepEqual(errors, []);
  });
  const authRequests = [];
  const rejectedRequests = [];
  await context.route("**/*", (route) => {
    const req = route.request();
    const url = new URL(req.url());
    if (url.origin !== base.origin) return route.abort();
    if (!url.pathname.startsWith("/api/")) return route.continue();
    if (url.pathname.startsWith("/api/auth/")) {
      authRequests.push([req.method(), url.pathname, req.headers().authorization]);
      if (url.pathname !== "/api/auth/workspace" || req.method() !== "POST" || req.headers().authorization) {
        return route.fulfill({ status: 401 });
      }
      const status = workspaceStatus();
      return route.fulfill({
        status,
        json: status === 200 ? { token: "workspace-fixture" } : { error: "Unavailable" },
      });
    }
    if (req.headers().authorization !== "Bearer workspace-fixture") {
      rejectedRequests.push(url.pathname);
      return route.fulfill({ status: 401 });
    }
    if (url.pathname === "/api/me") {
      return route.fulfill({ json: { id: 1, username: "ARTEX", auth_method: "local_workspace" } });
    }
    return route.fulfill({ status: 503, json: { error: "No fixture data" } });
  });
  return { context, page, authRequests, rejectedRequests };
}

test("Dashboard opens on first visit, reload and old entry links without local account controls", async (t) => {
  const { context, page, authRequests, rejectedRequests } = await openWorkspace(t);
  const overview = page.getByRole("heading", { name: "Overview", exact: true });
  for (const pathname of ["/", "/login/", "/setup/"]) {
    await page.goto(pathname);
    await overview.waitFor();
    assert.match(new URL(page.url()).pathname, /^\/dashboard\/?$/);
    assert.equal(await page.locator("input[type=password]").count(), 0);
  }
  await context.addCookies([{ name: "artex_token", value: "1", url: base.origin }]);
  await page.evaluate(() => localStorage.setItem("artex_token", "obsolete-fixture-session"));
  await page.reload();
  await overview.waitFor();
  assert.match(new URL(page.url()).pathname, /^\/dashboard\/?$/);

  const preferences = page.getByRole("button", { name: "Preferences", exact: true });
  await preferences.focus();
  await page.keyboard.press("Enter");
  const dialog = page.getByRole("dialog", { name: "Preferences" });
  await dialog.waitFor();
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  await preferences.and(page.locator(":focus")).waitFor();
  assert.equal(await page.getByText(/^(Change password|Sign out)$/i).count(), 0);
  assert.deepEqual(rejectedRequests, []);
  assert.ok(authRequests.length > 0);
  assert.deepEqual(
    authRequests,
    authRequests.map(() => ["POST", "/api/auth/workspace", undefined]),
  );
});

test("an unavailable local workspace can be retried without a login screen", async (t) => {
  let status = 503;
  const { page, rejectedRequests } = await openWorkspace(t, () => status);
  await page.goto("/");
  const retry = page.getByRole("button", { name: "Retry" });
  await retry.waitFor();
  assert.match(new URL(page.url()).pathname, /^\/dashboard\/?$/);
  assert.equal(await page.locator("input[type=password]").count(), 0);
  assert.deepEqual(rejectedRequests, []);
  status = 200;
  await retry.click();
  await page.getByRole("heading", { name: "Overview", exact: true }).waitFor();
});
