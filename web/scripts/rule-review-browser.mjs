// Run through ARTEX_TEST_REVIEW_BROWSER=1 go test ./server -run TestRuleReviewBrowser
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { test } from "node:test";

const { chromium } = createRequire(import.meta.url)("playwright");
const base = new URL(process.env.ARTEX_TEST_URL);
assert.equal(base.hostname, "127.0.0.1");

test("review, correct and approve exact rules without carrying a suggestion to another program", async (t) => {
  const browser = await chromium.launch({ executablePath: process.env.ARTEX_CHROMIUM });
  t.after(() => browser.close());
  const page = await browser.newPage({ baseURL: base.origin, locale: "en-US", serviceWorkers: "block" });
  page.setDefaultTimeout(12000);
  const external = [];
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  await page.route("**/*", (route) => {
    if (new URL(route.request().url()).origin === base.origin) return route.continue();
    external.push(route.request().url());
    return route.abort();
  });
  const button = (name) => page.getByRole("button", { name, exact: true });
  const field = (name) => page.getByLabel(name, { exact: true });
  const heading = (name) => page.getByRole("heading", { name, exact: true }).waitFor();
  await page.goto("/function/programs/");
  await page.getByRole("combobox", { name: "Switch program" }).selectOption({ label: "program A · #1" });
  await button("Review draft #1").click();
  await button("Edit as new draft").click();
  const original = await field("Source document").inputValue();
  await button("Parse rules").click();
  await page.getByText("Conflicting rules on lines: 1, 2").waitFor();
  for (const name of [
    "Program scope",
    "Exclusions",
    "Restrictions",
    "Prohibitions",
    "Conditions",
    "Needs clarification",
  ])
    await heading(name);
  assert.equal(await field("Rule text, item 3").inputValue(), "publication");
  assert.equal(await field("Rule text, item 4").inputValue(), "English");
  await button("Create draft").click();
  await heading("Revision #2");
  assert.equal(await button("Approve policy").count(), 0);
  await button("Edit as new draft").click();
  await field("Rule text, item 1").fill("Reviewed catalogue");
  await button("Reject item 2").click();
  await button("Reject item 5").click();
  await field("New rule category").selectOption("condition");
  await field("Source line").fill("4");
  await button("Add rule item").click();
  await field("Rule text, item 6").fill("Use English for titles");
  page.once("dialog", (dialog) => dialog.dismiss());
  await button("Parse rules").click();
  assert.equal(await field("Rule text, item 1").inputValue(), "Reviewed catalogue");
  await field("Source document").fill("Replacement");
  assert.equal(await button("Create draft").isDisabled(), true);
  await field("Source document").fill(original);
  await button("Create draft").click();
  await heading("Revision #3");
  await page.getByText("No decisions yet.").waitFor();
  await button("Approve policy").click();
  await field("Decision reason (required)").fill("Read and checked");
  await button("Confirm approval").click();
  await page.getByText("Read and checked").waitFor();
  await page.reload();
  await page.getByText("Read and checked").waitFor();
  await page.getByText("Use English for titles").waitFor();
  await page.getByText("Reviewed catalogue").waitFor();
  assert.equal(await page.getByText("Rejected", { exact: true }).count(), 2);
  assert.equal(await page.locator("blockquote").first().textContent(), "Scope: Catalogue");
  await page.getByRole("combobox", { name: "Switch program" }).selectOption({ label: "program B · #2" });
  const second = "Scope: Appendix B\nSee https://example.invalid/rules";
  await button("Import rules").click();
  await field("Rules file").setInputFiles({ name: "rules.txt", mimeType: "text/plain", buffer: Buffer.from(second) });
  await button("Save draft").click();
  await heading("Revision #1");
  assert.equal(await button("Approve policy").count(), 0);
  await button("Edit as new draft").click();
  assert.equal(await field("Source document").inputValue(), second);
  assert.equal(await field("Rule text, item 1").count(), 0);
  assert.equal(await page.getByText("Reviewed catalogue").count(), 0);
  // Return a late, simulated assistant response after the text changes.
  const wait = Promise.withResolvers();
  const ready = Promise.withResolvers();
  await page.route(
    "**/policy-versions/parse",
    async (route) => {
      const response = await route.fetch();
      const proposal = await response.json();
      proposal.rules_review.items[0].text = "Obsolete suggestion";
      ready.resolve();
      await wait.promise;
      await route.fulfill({ json: proposal });
    },
    { times: 1 },
  );
  await button("Parse rules").click();
  await ready.promise;
  await field("Source document").fill("Scope: revised B");
  wait.resolve();
  await button("Parse rules").click();
  assert.equal(await field("Rule text, item 1").inputValue(), "revised B");
  // Another editor appends a draft between parsing and saving. The API
  // must reject our outdated proposal without closing the editor.
  await field("Rule text, item 1").fill("Unsaved correction");
  await page.route(
    "**/policy-versions",
    async (route) => {
      const competing = await route.fetch({
        postData: { source_type: "manual", source_document: "Scope: newer revision", normalized_policy: {} },
      });
      assert.equal(competing.status(), 201);
      await route.continue();
    },
    { times: 1 },
  );
  await button("Create draft").click();
  await page.getByText("A newer revision exists. Check your edits and parse the rules again before saving.").waitFor();
  assert.equal(await field("Source document").inputValue(), "Scope: revised B");
  assert.equal(await field("Rule text, item 1").inputValue(), "Unsaved correction");
  await page.route("**/policy-versions/parse", (route) => route.fulfill({ status: 401 }), { times: 1 });
  page.once("dialog", (dialog) => dialog.accept());
  await button("Parse rules").click();
  await field("Source document").waitFor({ state: "hidden" });
  await page.reload();
  await button("Edit as new draft").click();
  assert.equal(await field("Source document").inputValue(), second);
  assert.deepEqual(errors, []);
  assert.deepEqual(external, []);
});
