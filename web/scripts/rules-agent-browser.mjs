// Serve build:static on loopback. With Playwright and Chromium available:
// ARTEX_TEST_URL=http://127.0.0.1:18964 node --test scripts/rules-agent-browser.mjs
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { createRequire } from "node:module";
import { after, before, test } from "node:test";

const { chromium } = createRequire(import.meta.url)("playwright");
const base = new URL(process.env.ARTEX_TEST_URL ?? "http://127.0.0.1:18964");
assert.ok(["localhost", "127.0.0.1", "[::1]"].includes(base.hostname));
const rulesURL = "https://rules.example.invalid/program";
const missingURL = "https://rules.example.invalid/no-rules";
const embeddedLink = "https://links.example.invalid/another-document";
const items = [
  ["scope", "Only the main application is in scope."],
  ["exclusion", "The staging environment is excluded."],
  ["prohibition", "Mass traffic is prohibited."],
  ["condition", "Only use test accounts."],
  ["clarification", "The rate limit is not yet specified."],
].map(([kind, text], i) => ({ line: i + 1, kind, text, rejected: false }));
const document = [...items.map(({ text }) => text), `See also: ${embeddedLink}`].join("\r\n");
function review(company) {
  return {
    source_document: document,
    rules_review: {
      company_id: company,
      base_policy_version_id: company === 1 ? 1 : 0,
      source_sha256: createHash("sha256").update(document).digest("hex"),
      items,
    },
    ambiguities: [{ line: 5, code: "unclear" }],
  };
}
const revision = (company, id, number) => ({
  company_id: company,
  policy_version_id: id,
  revision: number,
  version_label: "",
  source_type: "manual",
  status: "draft",
  created_by: "user:1",
  created_at: "2026-01-02T00:00:00Z",
  content_sha256: String(id).repeat(64).slice(0, 64),
  decisions: [],
});
const active = {
  ...revision(1, 1, 1),
  status: "approved",
  decisions: [
    { status: "approved", actor_id: 1, reason: "Approved by the fixture operator", decided_at: "2026-01-03T00:00:00Z" },
  ],
};
const firstDocument = "Program A's existing approved rules.";
const label = (page, name) => page.getByLabel(name, { exact: true });
const button = (page, name) => page.getByRole("button", { name, exact: true });
const ask = (page) => button(page, "Ask agent to fill draft").click();
const fillURL = (page, url = rulesURL) => label(page, "Rules page URL").fill(url);

let browser;
before(async () => {
  browser = await chromium.launch({ executablePath: process.env.ARTEX_CHROMIUM });
});
after(() => browser?.close());

async function fixture(t) {
  const page = await browser.newPage({ baseURL: base.origin, locale: "en-US", serviceWorkers: "block" });
  page.setDefaultTimeout(7500);
  const externalRequests = [];
  const pageErrors = [];
  const requests = [];
  const writes = [];
  const prepared = [];
  const activeGates = new Set();
  const programs = [
    { id: 1, name: "Program A", scope: [], asset_count: 0 },
    { id: 2, name: "Program B", scope: [], asset_count: 0 },
  ];
  const policies = new Map([
    [
      1,
      { meta: active, detail: { ...active, source_document: firstDocument, normalized_policy: {}, ambiguities: [] } },
    ],
  ]);
  t.after(async () => {
    for (const release of activeGates) release();
    await page.close();
    assert.deepEqual(externalRequests, [], "the browser attempted to load an external URL");
    assert.deepEqual(pageErrors, []);
  });
  page.on("pageerror", (e) => pageErrors.push(e.message));
  await page.context().route("**/*", async (route) => {
    const req = route.request();
    const { origin, pathname } = new URL(req.url());
    if (origin !== base.origin) {
      externalRequests.push(req.url());
      return route.abort();
    }
    const method = req.method();
    if (!pathname.startsWith("/api/")) return route.continue();
    if (pathname === "/api/auth/workspace") return route.fulfill({ json: { token: "fixture-session" } });
    if (pathname === "/api/me") {
      return route.fulfill({ json: { id: 1, username: "fixture", auth_method: "local_workspace" } });
    }
    if (pathname === "/api/companies") return route.fulfill({ json: programs });
    const existing = pathname.match(/^\/api\/companies\/(\d+)\/policy-versions\/rules-review$/);
    if (pathname === "/api/programs/rules-review" || existing) {
      requests.push({ method, body: req.postDataJSON(), authorization: req.headers().authorization });
      const gate = prepared.shift();
      gate?.started();
      if (gate) await gate.wait;
      const response = gate?.response ?? { status: 200, json: review(existing ? Number(existing[1]) : 0) };
      try {
        await route.fulfill(response);
      } catch (error) {
        // Cancellation can close the browser's request before the previously
        // assigned result reaches it. Other fixture errors are test failures.
        if (!gate || !/cancel|abort|closed|invalid interception/i.test(String(error))) throw error;
      } finally {
        gate?.settle();
      }
      return;
    }
    const collection = pathname.match(/^\/api\/companies\/(\d+)\/policy-versions(?:\/(\d+))?$/);
    if (method === "POST") {
      const body = req.postDataJSON();
      writes.push({ path: pathname, body });
      if (req.headers().authorization !== "Bearer fixture-session") return route.fulfill({ status: 401 });
      if (pathname === "/api/programs") {
        programs.push({ id: 3, name: body.name, scope: [], asset_count: 0 });
        const meta = revision(3, 3, 1);
        const rules = { ...body.normalized_policy.rules_review, company_id: 3 };
        policies.set(3, {
          meta,
          detail: { ...meta, ...body, normalized_policy: { rules_review: rules }, ambiguities: review(3).ambiguities },
        });
        return route.fulfill({ status: 201, json: meta });
      }
      if (collection && !collection[2]) {
        const company = Number(collection[1]);
        const latest = [...policies.values()].filter((row) => row.meta.company_id === company).length;
        const id = Math.max(...policies.keys()) + 1;
        const meta = {
          ...revision(company, id, latest + 1),
          version_label: body.version_label ?? "",
          source_type: body.source_type,
          ...(body.source_url && { source_url: body.source_url }),
        };
        policies.set(id, {
          meta,
          detail: { ...body, ...meta, source_url: meta.source_url, ambiguities: review(company).ambiguities },
        });
        return route.fulfill({ status: 201, json: meta });
      }
      // Approval/revocation is never part of these operator flows.
      if (/\/policy-versions\//.test(pathname)) return route.fulfill({ status: 405 });
    }
    if (collection) {
      const [, company, id] = collection;
      if (id) {
        const row = policies.get(Number(id));
        if (row?.meta.company_id !== Number(company)) return route.fulfill({ status: 404 });
        return route.fulfill({ json: row.detail });
      }
      const versions = [...policies.values()]
        .map(({ meta }) => meta)
        .filter((meta) => meta.company_id === Number(company));
      return route.fulfill({ json: versions.sort((a, b) => b.revision - a.revision) });
    }
    return route.fulfill({ json: {} });
  });

  function prepare(response) {
    const started = Promise.withResolvers();
    const wait = Promise.withResolvers();
    const settled = Promise.withResolvers();
    activeGates.add(wait.resolve);
    prepared.push({ response, started: started.resolve, wait: wait.promise, settle: settled.resolve });
    return {
      started: started.promise,
      deliver: async () => {
        wait.resolve();
        activeGates.delete(wait.resolve);
        await settled.promise;
      },
    };
  }
  return { page, prepare, requests, writes };
}

function assertRequests(requests, urls) {
  assert.deepEqual(
    requests,
    urls.map((url) => ({ method: "POST", body: { url }, authorization: "Bearer fixture-session" })),
  );
}

function sourcePreview(page) {
  return page.locator("section").filter({ has: page.getByRole("heading", { name: "Source document", exact: true }) });
}

async function assertSuggestion(page, sourceLabel) {
  await button(page, "Reject suggestions").waitFor();
  assert.equal(await label(page, sourceLabel).inputValue(), document.replaceAll("\r\n", "\n"));
  for (const [index, section] of [
    [0, "Program scope"],
    [1, "Exclusions"],
    [2, "Prohibitions"],
    [3, "Conditions"],
    [4, "Needs clarification"],
  ]) {
    const group = page.locator("section").filter({ has: page.getByRole("heading", { name: section, exact: true }) });
    const text = items[index].text;
    assert.equal(await label(page, `Rule text, item ${index + 1}`).inputValue(), text);
    await group.locator("blockquote").filter({ hasText: text }).last().waitFor();
  }
  await page.getByRole("heading", { name: "Restrictions", exact: true }).waitFor();
}

test("one explicit request fills a first draft, with editable fields and the original rules for comparison", {
  timeout: 30000,
}, async (t) => {
  const { page, requests, writes } = await fixture(t);
  await page.goto("/function/programs/");
  await page.getByRole("link", { name: "Add program" }).click();
  await label(page, "Program name").fill("Программа C");
  await fillURL(page);
  assertRequests(requests, []);
  await ask(page);
  await assertSuggestion(page, "Rules text");
  assertRequests(requests, [rulesURL]);
  assert.deepEqual(writes, [], "agent response must not persist a draft");
  const correction = "Operator clarified: only the public main page.";
  await label(page, "Rule text, item 1").fill(correction);
  await page.locator("blockquote").filter({ hasText: items[0].text }).waitFor();

  await button(page, "Create program").click();
  await page.getByRole("heading", { name: "Revision #1" }).waitFor();
  assert.equal(writes.length, 1);
  assert.equal(writes[0].path, "/api/programs");
  assert.equal(writes[0].body.name, "Программа C");
  assert.equal(writes[0].body.source_document, document);
  assert.ok(JSON.stringify(writes[0].body.normalized_policy).includes(correction));
  assert.ok(JSON.stringify(writes[0].body.normalized_policy).includes(items[4].text));
  assert.equal(JSON.stringify(writes[0].body).includes(rulesURL), false);
  assert.equal(Object.hasOwn(writes[0].body, "status"), false);

  await page.reload();
  await page.getByRole("heading", { name: "Revision #1" }).waitFor();
  await page.getByText("Draft", { exact: true }).waitFor();
  assert.equal(await sourcePreview(page).locator("pre").textContent(), document);
  await page.getByText(correction, { exact: false }).first().waitFor();
  assertRequests(requests, [rulesURL]);
  assert.equal(writes.length, 1);
});

test("cancel, error and reject preserve manual changes; a separate save adds a draft without touching the approved rules", {
  timeout: 30000,
}, async (t) => {
  const { page, prepare, requests, writes } = await fixture(t);
  await page.goto("/function/programs/?company=1");
  await button(page, "Edit as new draft").click();
  const manual = "Program A's manual draft, not yet saved.";
  await label(page, "Source document").fill(manual);
  await fillURL(page);
  assertRequests(requests, []);
  const replace = label(page, "Replace current draft fields");
  await replace.check();

  const canceled = prepare();
  await ask(page);
  await button(page, "Cancel request").waitFor();
  await canceled.started;
  await button(page, "Cancel request").click();
  await canceled.deliver();
  assert.equal(await label(page, "Source document").inputValue(), manual);
  assert.equal(await button(page, "Reject suggestions").count(), 0);

  await fillURL(page, missingURL);
  await replace.check();
  const failed = prepare({ status: 422, json: { error: "No rules were found on this page." } });
  await ask(page);
  await button(page, "Cancel request").waitFor();
  await failed.started;
  await failed.deliver();
  await page
    .getByRole("alert")
    .filter({ hasText: /no rules|rules.*not found/i })
    .waitFor();
  assert.equal(await label(page, "Source document").inputValue(), manual);
  assert.deepEqual(writes, []);

  await fillURL(page);
  await replace.check();
  await ask(page);
  await assertSuggestion(page, "Source document");
  await button(page, "Reject suggestions").click();
  assert.equal(await label(page, "Source document").inputValue(), manual);
  assert.deepEqual(writes, []);

  await replace.check();
  await ask(page);
  await assertSuggestion(page, "Source document");
  await button(page, "Create draft").click();
  await page.getByRole("heading", { name: "Revision #2" }).waitFor();
  assert.deepEqual(
    writes.map(({ path }) => path),
    ["/api/companies/1/policy-versions"],
  );
  assert.equal(writes[0].body.source_document, document);
  await page.getByText("Draft", { exact: true }).waitFor();
  await button(page, "Program policy").click();
  await page.getByRole("heading", { name: "Revision #1" }).waitFor();
  assert.equal(await sourcePreview(page).locator("pre").textContent(), firstDocument);
  await page.getByText("Approved", { exact: true }).first().waitFor();
  assertRequests(requests, [rulesURL, missingURL, rulesURL, rulesURL]);
});

test("a late reply for program A never changes the open draft for program B", { timeout: 30000 }, async (t) => {
  const { page, prepare, requests, writes } = await fixture(t);
  await page.goto("/function/programs/?company=1");
  await button(page, "Edit as new draft").click();
  await fillURL(page);
  await label(page, "Replace current draft fields").check();
  const pending = prepare();
  await ask(page);
  await button(page, "Cancel request").waitFor();
  await pending.started;
  await page.getByRole("combobox", { name: "Switch program" }).selectOption("2");
  await button(page, "Create draft").click();
  await label(page, "Source document").fill("Program B's separate rules.");
  await pending.deliver();
  assert.equal(await label(page, "Source document").inputValue(), "Program B's separate rules.");
  assert.equal(await button(page, "Reject suggestions").count(), 0);
  assertRequests(requests, [rulesURL]);
  assert.deepEqual(writes, []);
});

test("a conflicting draft save keeps both the proposed source and operator edits", { timeout: 30000 }, async (t) => {
  const { page, requests } = await fixture(t);
  await page.goto("/function/programs/?company=1");
  await button(page, "Edit as new draft").click();
  await fillURL(page);
  await label(page, "Replace current draft fields").check();
  await ask(page);
  await assertSuggestion(page, "Source document");
  const correction = "Operator correction for the catalogue";
  await label(page, "Rule text, item 1").fill(correction);
  await page.route("**/api/companies/1/policy-versions", async (route) => {
    if (route.request().method() !== "POST") return route.fallback();
    return route.fulfill({ status: 409, json: { error: "Revision changed" } });
  });
  await button(page, "Create draft").click();
  await page
    .getByRole("alert")
    .filter({ hasText: /rules have changed/i })
    .waitFor();
  assert.equal(await label(page, "Rule text, item 1").inputValue(), correction);
  assert.equal(await label(page, "Source document").inputValue(), document.replaceAll("\r\n", "\n"));
  assertRequests(requests, [rulesURL]);
});
