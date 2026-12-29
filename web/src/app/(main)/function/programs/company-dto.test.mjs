import { api } from "@/lib/api";

import {
  A,
  assertStored,
  assets,
  B,
  browser,
  confirmDelete,
  directoryPath,
  fixture,
  item,
  openSidebar,
  panel,
  picker,
  programs,
  useCompanyStore,
} from "./company-harness.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const overflow = Number.MAX_SAFE_INTEGER + 1;
const scope = { id: 3, company_id: B.id, kind: "domain", domain: "example.test", raw: "example.test" };
const withScope = (row) => ({ ...B, scope: [row] });

const malformedDirectories = [
  ["duplicate company IDs", [B, { ...B, name: "Duplicate" }]],
  ["zero ID", [{ ...B, id: 0 }]],
  ["negative ID", [{ ...B, id: -2 }]],
  ["overflow ID", [{ ...B, id: overflow }]],
  ["string asset_count", [{ ...B, asset_count: "2" }]],
  ["object asset_count", [{ ...B, asset_count: {} }]],
  ["negative asset_count", [{ ...B, asset_count: -1 }]],
  ["fractional asset_count", [{ ...B, asset_count: 0.1 }]],
  ["overflow asset_count", [{ ...B, asset_count: overflow }]],
  ["missing asset_count", [{ ...B, asset_count: undefined }]],
  ["object scope", [{ ...B, scope: { length: 1 } }]],
  ["string scope", [{ ...B, scope: "scope" }]],
  ["missing scope", [{ ...B, scope: undefined }]],
  ["null scope", [{ ...B, scope: null }]],
  ["null scope element", [withScope(null)]],
  ["string scope ID", [withScope({ ...scope, id: "3" })]],
  ["foreign scope company ID", [withScope({ ...scope, company_id: A.id })]],
  ["unknown scope kind", [withScope({ ...scope, kind: "unsupported" })]],
  ["missing scope raw", [withScope({ ...scope, raw: undefined })]],
  ["object scope domain", [withScope({ ...scope, domain: {} })]],
  ["non-string scope net", [withScope({ ...scope, net: 1 })]],
  ["non-string scope value", [withScope({ ...scope, value: true })]],
  ["non-string scope reason", [withScope({ ...scope, reason: null })]],
  ["mixed array with invalid scope", [B, { id: 3, name: "C", asset_count: 1, scope: [{}] }]],
  ["object company logo", [{ ...B, logo: {} }]],
  ["non-string company name", [{ ...B, name: 7 }]],
  ["null company element", [null]],
  ["object top-level", {}],
  ["string top-level", "programs"],
  ["number top-level", 17],
  ["boolean top-level", true],
];

test("malformed directory never replaces the committed snapshot or invalidates Programs", async (t) => {
  for (const [label, invalid] of malformedDirectories) {
    await t.test(label, async (t) => {
      const env = fixture(t);
      env.visit(`${programs}?company=1&policy=7`);
      const page = env.programsPage();
      await env.reply(env.lastRequest(), [A, B]);
      const sidebar = env.sidebar();
      await env.reply(env.lastRequest(), [A, B]);
      const snapshot = useCompanyStore.getState().directory;

      openSidebar(env, sidebar);
      await env.reply(env.lastRequest(), invalid);

      assertStored(A);
      assert.strictEqual(useCompanyStore.getState().directory, snapshot);
      assert.equal(browser.location.search, "?company=1&policy=7");
      assert.equal(picker(page)?.props.value, A.id);
      assert.equal(panel(page)?.props.companyId, A.id);
      assert.ok(item(sidebar, A));
      assert.ok(item(sidebar, B));
    });
  }
});

test("Assets keeps its table when an otherwise successful directory has malformed scope", async (t) => {
  const env = fixture(t);
  env.visit(assets);
  const sidebar = env.sidebar();
  await env.reply(env.lastRequest(), [A, B]);
  item(sidebar, A).props.onSelect();
  env.render();
  const page = env.assetsPage();
  await env.reply(env.lastRequest(), [A, B]);
  refreshAssets(env, page);
  await env.reply(env.lastRequest(), [{ ...B, scope: "scope" }]);
  assertStored(A);
  assert.ok(page.find((node) => node.props["aria-label"] === "Delete program Program A"));
});

test("scope DTO accepts backend fields and null top-level is a valid empty catalog", async (t) => {
  const env = fixture(t);
  env.visit(`${programs}?company=1&policy=7`);
  const page = env.programsPage();
  const scoped = withScope({ ...scope, reason: "operator rationale" });
  await env.reply(env.lastRequest(), [A, scoped]);
  assertStored(A);
  assert.deepEqual(useCompanyStore.getState().directory.rows, [A, scoped]);
  const sidebar = env.sidebar();
  await env.reply(env.lastRequest(), null);
  assertStored(null);
  assert.deepEqual(useCompanyStore.getState().directory.rows, []);
  assert.equal(browser.location.search, "");
  assert.equal(picker(page)?.props.value, "");
  assert.equal(panel(page), undefined);
  assert.equal(item(sidebar, A), undefined);
});

const malformedDeletes = [
  ["missing count", { deleted: 1 }],
  ["string count", { deleted: 1, assets_deleted: "invalid" }],
  ["null count", { deleted: 1, assets_deleted: null }],
  ["negative count", { deleted: 1, assets_deleted: -1 }],
  ["shared assets deleted", { deleted: 1, assets_deleted: 1 }],
  ["fractional count", { deleted: 1, assets_deleted: 1.5 }],
  ["overflow count", { deleted: 1, assets_deleted: overflow }],
  ["deleted: 0", { deleted: 0, assets_deleted: 1 }],
  ["malformed object", [{ deleted: 1, assets_deleted: 1 }]],
  ["null response", null],
];

async function readyAssets(t) {
  const env = fixture(t);
  env.visit(assets);
  const sidebar = env.sidebar();
  await env.reply(env.lastRequest(), [A, B]);
  item(sidebar, A).props.onSelect();
  env.render();
  const page = env.assetsPage();
  await env.reply(env.lastRequest(), [A, B]);
  assertStored(A);
  return { env, page, sidebar };
}

function refreshAssets(env, page) {
  const button = page.find(
    (node) => node.type === "Button" && Array.isArray(node.props.children) && node.props.children.includes("Refresh"),
  );
  button.props.onClick();
  env.render();
  return env.lastRequest(directoryPath);
}

const hasProgramRow = (page, row) =>
  Boolean(page.find((node) => node.props["aria-label"] === `Delete program ${row.name}`));

test("DELETE validation precedes store mutation, local row removal, toast and reload", async (t) => {
  for (const [label, invalid] of malformedDeletes) {
    await t.test(label, async (t) => {
      const { env, page } = await readyAssets(t);
      const directory = useCompanyStore.getState().directory;
      const deleting = confirmDelete(env, page);
      const callCount = env.calls.length;
      await env.reply(deleting, invalid);

      assertStored(A);
      assert.strictEqual(useCompanyStore.getState().directory, directory);
      assert.ok(hasProgramRow(page, A));
      assert.equal(env.calls.length, callCount);
      assert.equal(env.toasts.length, 1);
      assert.match(env.toasts[0], /^Delete failed:/);
    });
  }
});

test("committed DELETE removes the row immediately and a reload 503 does not bring it back", async (t) => {
  const { env, page } = await readyAssets(t);
  const stale = refreshAssets(env, page);
  await env.reply(confirmDelete(env, page), { deleted: 1, assets_deleted: 0 });

  assertStored(null);
  assert.equal(hasProgramRow(page, A), false);
  assert.equal(hasProgramRow(page, B), true);
  assert.deepEqual(env.toasts, ["Program deleted"]);

  const reloading = env.lastRequest(directoryPath);
  await env.reply(reloading, { error: "directory unavailable" }, 503);
  assert.ok(stale.signal.aborted);
  await env.reply(stale, [A, B]);
  assertStored(null);
  assert.equal(hasProgramRow(page, A), false);
  assert.equal(hasProgramRow(page, B), true);
});

test("valid late DELETE keeps the newly selected B", async (t) => {
  const { env, page, sidebar } = await readyAssets(t);
  const deleting = confirmDelete(env, page);
  item(sidebar, B).props.onSelect();
  env.render();
  const beforeDeletion = env.lastRequest();
  await env.reply(beforeDeletion, [A, B]);
  assertStored(B);

  await env.reply(deleting, { deleted: 1, assets_deleted: 0 });
  assertStored(B);
  assert.equal(hasProgramRow(page, A), false);

  await env.reply(env.lastRequest(), [B]);
  assertStored(B);
  assert.equal(hasProgramRow(page, B), true);
});

test("API rejects a malformed successful DELETE and accepts validated counts", async (t) => {
  const env = fixture(t);
  for (const [, payload] of malformedDeletes) {
    const outcome = assert.rejects(api.deleteCompany(A.id), { status: 502 });
    await env.reply(env.lastRequest(`${directoryPath}/${A.id}`), payload);
    await outcome;
  }
  const invalidJSON = assert.rejects(api.deleteCompany(A.id), { name: "SyntaxError" });
  env.lastRequest(`${directoryPath}/${A.id}`).resolve(new Response("{"));
  await invalidJSON;

  const receipt = { deleted: 1, assets_deleted: 0 };
  const accepted = assert.rejects(api.deleteCompany(A.id), { status: 502 });
  await env.reply(env.lastRequest(`${directoryPath}/${A.id}`), receipt, 202);
  await accepted;

  const outcome = api.deleteCompany(A.id);
  await env.reply(env.lastRequest(`${directoryPath}/${A.id}`), receipt);
  assert.deepEqual(await outcome, receipt);
});

test("a malformed Programs refresh cannot discard the verified same-owner directory", async (t) => {
  const env = fixture(t);
  env.visit(`${programs}?company=1&policy=7`);
  const page = env.programsPage();
  await env.reply(env.lastRequest(), [A, B]);
  const snapshot = useCompanyStore.getState().directory;
  panel(page).props.reloadDirectory();
  env.render();
  await env.reply(env.lastRequest(), [{ ...B, scope: {} }]);
  assertStored(A);
  assert.equal(useCompanyStore.getState().directory, snapshot);
  assert.equal(browser.location.search, "?company=1&policy=7");
  assert.equal(panel(page)?.props.companyId, A.id);
  assert.equal(picker(page)?.props.value, A.id);
});
