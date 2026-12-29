import {
  A,
  active,
  assertStored,
  assertUnfilteredRequests,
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

test("fresh sidebar directory and successful Assets deletion both clear program A", async (t) => {
  const env = fixture(t);
  env.visit(`${programs}?company=1`);
  const picker = env.programsPage();
  await env.reply(env.lastRequest(), [A, B]);
  assert.equal(active(), 1);
  const sidebar = env.sidebar();
  await env.reply(env.lastRequest(), [A, B]);
  assert.ok(item(sidebar, A));
  openSidebar(env, sidebar);
  await env.reply(env.lastRequest(), [B]);
  assert.ok(item(sidebar, B));
  assert.equal(item(sidebar, A), undefined);
  const afterSidebar = active();
  picker.unmount();
  sidebar.unmount();

  useCompanyStore.getState().setCompany(A.id, A.name);
  env.visit(assets);
  const page = env.assetsPage();
  await env.reply(env.lastRequest(), [A, B]);
  const deleting = confirmDelete(env, page);
  await env.reply(deleting, { deleted: 1, assets_deleted: 0 });
  assert.ok(env.toasts.includes("Program deleted"));
  await env.reply(env.lastRequest(), [B]);
  assert.ok(page.find((node) => node.props["aria-label"] === "Delete program Program B"));
  assert.deepEqual({ afterSidebar, afterDelete: active() }, { afterSidebar: null, afterDelete: null });
});

test("sidebar reconciles the URL, picker, store and panel without trusting the ProgramsPage snapshot", async (t) => {
  const env = fixture(t);
  env.visit(`${programs}?company=1&policy=7&display=retained`);
  const page = env.programsPage();
  await env.reply(env.lastRequest(), [A, B]);
  const sidebar = env.sidebar();
  await env.reply(env.lastRequest(), [A, B]);
  assertStored(A);
  assert.equal(picker(page)?.props.value, 1);
  assert.equal(panel(page)?.props.companyId, 1);
  openSidebar(env, sidebar);
  await env.reply(env.lastRequest(), [B]);
  assert.equal(item(sidebar, A), undefined);
  assert.ok(item(sidebar, B));
  assertStored(null);
  assert.equal(browser.location.searchParams.has("company"), false);
  assert.equal(browser.location.searchParams.has("policy"), false);
  assert.equal(browser.location.searchParams.get("display"), "retained");
  assert.equal(panel(page), undefined);
  assert.ok(!picker(page) || picker(page).props.value === "");
  await assertUnfilteredRequests(env);

  item(sidebar, B).props.onSelect();
  env.render();
  assert.equal(browser.location.searchParams.get("company"), String(B.id));
  assertStored(null);
  assert.equal(panel(page), undefined);
  for (const call of env.calls.filter((call) => call.path === directoryPath && !call.replied && !call.signal?.aborted))
    await env.reply(call, [B]);
  assertStored(B);
  assert.equal(picker(page)?.props.value, 2);
  assert.equal(panel(page)?.props.companyId, 2);
});

test("the deletion dialog identifies its target and cancellation sends no write", async (t) => {
  const env = fixture(t);
  useCompanyStore.getState().setCompany(A.id, A.name);
  env.visit(assets);
  const page = env.assetsPage();
  await env.reply(env.lastRequest(), [A, B]);
  const directory = useCompanyStore.getState().directory;

  page.find((node) => node.props["aria-label"] === `Delete program ${A.name}`).props.onClick();
  env.render();
  const dialog = page.find((node) => node.type === "AlertDialog" && node.props.open);
  assert.ok(dialog);
  assert.ok(
    page.find((node) => node.type === "AlertDialogTitle" && node.props.children === "Delete program · Program A · #1"),
  );
  assert.equal(
    page.find((node) => node.props.id === "delete-assets-opt"),
    undefined,
  );
  assert.equal(env.calls.filter((call) => call.method === "DELETE").length, 0);

  dialog.props.onOpenChange(false); // The Cancel control closes the dialog.
  env.render();
  assert.equal(
    page.find((node) => node.type === "AlertDialog" && node.props.open),
    undefined,
  );
  assert.equal(env.calls.filter((call) => call.method === "DELETE").length, 0);
  assertStored(A);
  assert.equal(useCompanyStore.getState().directory, directory);
  assert.deepEqual(env.toasts, []);
});

test("Assets clears the deleted active ID and persisted label before directory reload", async (t) => {
  const env = fixture(t);
  useCompanyStore.getState().setCompany(A.id, A.name);
  env.visit(assets);
  const page = env.assetsPage();
  await env.reply(env.lastRequest(), [A, B]);
  const deleting = confirmDelete(env, page);
  assert.equal(deleting.method, "DELETE");
  assert.deepEqual(JSON.parse(deleting.body), { confirm_program_id: A.id });
  assert.deepEqual(env.toasts, []);
  const dialog = page.find((node) => node.type === "AlertDialog" && node.props.open);
  const action = page.find((node) => node.type === "AlertDialogAction" && node.props.children === "Deleting…");
  const cancel = page.find(
    (node) => node.type === "AlertDialogCancel" && node.props.children === "Cancel" && node.props.disabled,
  );
  assert.ok(cancel);
  assert.ok(action?.props.disabled);
  dialog.props.onOpenChange(false); // Escape during the pending deletion.
  action.props.onClick({ preventDefault: () => undefined });
  await env.flush();
  assert.ok(page.find((node) => node.type === "AlertDialog" && node.props.open));
  assert.equal(env.calls.filter((call) => call.method === "DELETE").length, 1);
  assertStored(A);
  await env.reply(deleting, { deleted: 1, assets_deleted: 0 });
  assertStored(null);
  await assertUnfilteredRequests(env);
  await env.reply(env.lastRequest(), [B]);
  assert.ok(page.find((node) => node.props["aria-label"] === "Delete program Program B"));
  assert.equal(
    page.find((node) => node.props["aria-label"] === "Delete program Program A"),
    undefined,
  );

  const cursor = env.calls.length;
  env.visit(`${assets}?tab=ip`);
  await new Promise((resolve) => setTimeout(resolve, 10));
  assert.deepEqual(
    env.calls
      .slice(cursor)
      .filter((call) => call.path.startsWith("/api/assets?"))
      .map((call) => call.path),
    ["/api/assets?type=ip&limit=50&offset=0"],
  );
});

test("deletion of inactive A preserves active B", async (t) => {
  const env = fixture(t);
  useCompanyStore.getState().setCompany(B.id, B.name);
  env.visit(assets);
  const page = env.assetsPage();
  await env.reply(env.lastRequest(), [A, B]);
  await env.reply(confirmDelete(env, page), { deleted: 1, assets_deleted: 0 });
  assertStored(B);
  await env.reply(env.lastRequest(), [B]);
  assertStored(B);
});

test("a late DELETE success for A cannot clear B selected while the request was pending", async (t) => {
  const env = fixture(t);
  useCompanyStore.getState().setCompany(A.id, A.name);
  env.visit(assets);
  const page = env.assetsPage();
  await env.reply(env.lastRequest(), [A, B]);
  const sidebar = env.sidebar();
  await env.reply(env.lastRequest(), [A, B]);
  const deleting = confirmDelete(env, page);
  item(sidebar, B).props.onSelect();
  env.render();
  assertStored(B);
  assert.equal(deleting.signal?.aborted, false, "switching the filter does not cancel the delete");
  await env.reply(deleting, { deleted: 1, assets_deleted: 0 });
  assertStored(B);
  await env.reply(env.lastRequest(), [B]);
  assertStored(B);
});

test("failed or abandoned Assets deletion cannot clear the current program", async (t) => {
  const env = fixture(t);
  useCompanyStore.getState().setCompany(A.id, A.name);
  env.visit(assets);
  const page = env.assetsPage();
  await env.reply(env.lastRequest(), [A, B]);
  const directory = useCompanyStore.getState().directory;
  for (const [status, error] of [
    [409, "Program has protected policy history and cannot be deleted."],
    [503, "database unavailable"],
  ]) {
    await env.reply(confirmDelete(env, page), { error }, status);
    assertStored(A);
    assert.equal(useCompanyStore.getState().directory, directory);
    assert.equal(env.toasts.at(-1), `Delete failed: ${error}`);
  }

  const unconfirmed = confirmDelete(env, page);
  await env.reply(unconfirmed, { deleted: 0, assets_deleted: 0 });
  assertStored(A);
  assert.ok(!env.toasts.includes("Program deleted"));

  const canceled = confirmDelete(env, page);
  page.unmount();
  assert.ok(canceled.signal.aborted);
  // Fetch ignores cancellation and answers successfully after the component
  // has been torn down. No stale toast, request, or state write can escape.
  const toastCount = env.toasts.length;
  const callCount = env.calls.length;
  await env.reply(canceled, { deleted: 1, assets_deleted: 0 });
  assertStored(A);
  assert.equal(env.toasts.length, toastCount);
  assert.equal(env.calls.length, callCount);
});

test("aborted sidebar response cannot clear the current program or rewrite its URL", async (t) => {
  const env = fixture(t);
  env.visit(`${programs}?company=2&policy=7`);
  const page = env.programsPage();
  await env.reply(env.lastRequest(), [A, B]);
  const sidebar = env.sidebar();
  const stale = env.lastRequest();
  openSidebar(env, sidebar);
  assert.ok(stale.signal.aborted);
  await env.reply(env.lastRequest(), [B]);
  await env.reply(stale, [A]);
  assertStored(B);
  assert.ok(item(sidebar, B));
  assert.equal(item(sidebar, A), undefined);
  assert.equal(browser.location.search, "?company=2&policy=7");
  assert.equal(picker(page)?.props.value, 2);
  assert.equal(panel(page)?.props.companyId, 2);
});

test("a newer successful Assets snapshot aborts an older sidebar read before a late 401", async (t) => {
  const env = fixture(t);
  useCompanyStore.getState().setCompany(B.id, B.name);
  env.visit(assets);
  const sidebar = env.sidebar();
  const stale = env.lastRequest();
  const page = env.assetsPage();
  await env.reply(env.lastRequest(), [B]);
  assert.ok(stale.signal.aborted);
  await env.reply(stale, { error: "session expired" }, 401);
  assert.equal(browser.location.pathname, assets);
  assertStored(B);
  assert.ok(item(sidebar, B));
  assert.equal(item(sidebar, A), undefined);
  assert.ok(page.find((node) => node.props["aria-label"] === "Delete program Program B"));
});

test("a missing company deep link still shows not-found with a retry action", async (t) => {
  const env = fixture(t);
  env.visit(`${programs}?company=1&policy=7`);
  const page = env.programsPage();
  await env.reply(env.lastRequest(), [B]);
  assertStored(null);
  assert.equal(panel(page), undefined);
  const error = page.find((node) => node.props.message === "Program or policy version not found.");
  assert.equal(typeof error?.props.retry, "function");
  error.props.retry();
  env.render();
  await env.reply(env.lastRequest(), [B]);
  assertStored(null);
  assert.equal(
    page.find((node) => node.props.message === "Program or policy version not found."),
    undefined,
  );
});

test("a sidebar snapshot cannot stand in for the pending ProgramsPage confirmation", async (t) => {
  const env = fixture(t);
  env.visit(`${programs}?company=1`);
  const page = env.programsPage();
  await env.reply(env.lastRequest(), [A, B]);
  assertStored(A);
  env.visit(`${programs}?company=2`);
  const stale = env.lastRequest();
  const sidebar = env.sidebar();
  await env.reply(env.lastRequest(), [B]);
  assert.ok(stale.signal.aborted);
  assert.ok(item(sidebar, B));
  assertStored(null);
  assert.equal(panel(page), undefined);

  await env.reply(stale, [A]);
  assertStored(null);
  assert.equal(panel(page), undefined);
  assert.equal(browser.location.search, "?company=2");
  await env.reply(env.lastRequest(), [B]);
  assertStored(B);
  assert.equal(panel(page)?.props.companyId, B.id);
});

test("a ProgramsPage response started before sidebar invalidation cannot revive the removed route", async (t) => {
  const env = fixture(t);
  env.visit(`${programs}?company=1&policy=7`);
  const page = env.programsPage();
  await env.reply(env.lastRequest(), [A, B]);
  const sidebar = env.sidebar();
  await env.reply(env.lastRequest(), [A, B]);
  panel(page).props.reloadDirectory();
  env.render();
  const stale = env.lastRequest();
  openSidebar(env, sidebar);
  await env.reply(env.lastRequest(), [B]);
  assertStored(null);
  assert.equal(browser.location.search, "");
  await env.reply(stale, [A, B]);
  assertStored(null);
  assert.equal(browser.location.search, "");
  assert.equal(panel(page), undefined);
  assert.ok(!picker(page) || picker(page).props.value === "");
});

test("only a valid directory can clear the persisted filter; a null backend slice is empty", async (t) => {
  const env = fixture(t);
  env.visit(assets);
  useCompanyStore.getState().setCompany(A.id, A.name);
  const sidebar = env.sidebar();
  await env.reply(env.lastRequest(), [{ name: "no ID" }]);
  assertStored(A);
  openSidebar(env, sidebar);
  await env.reply(env.lastRequest(), null);
  assertStored(null);
  await assertUnfilteredRequests(env);
});
