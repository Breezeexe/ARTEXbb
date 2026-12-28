import { api } from "@/lib/api";

import {
  A,
  assertStored,
  assets,
  B,
  browser,
  directoryPath,
  fixture,
  item,
  localStorage,
  openSidebar,
  panel,
  picker,
  programs,
  useCompanyStore,
} from "./company-harness.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const session = "test-session";
const routeA = "?company=1&policy=7&display=retained";

function committed(rows) {
  assert.deepEqual(useCompanyStore.getState().directory?.rows, rows);
  assert.equal(localStorage.getItem("artex_token"), session, "no stale request may log out this session");
}

function programView(page, selected, rows) {
  committed(rows);
  assertStored(selected);
  assert.equal(browser.location.pathname, programs);
  assert.equal(browser.location.search, selected ? routeA : "?display=retained");
  assert.equal(picker(page)?.props.value, selected?.id ?? "");
  assert.equal(panel(page)?.props.companyId, selected?.id);
}

async function setup(t) {
  const env = fixture(t);
  localStorage.setItem("artex_token", session);
  env.visit(`${programs}${routeA}`);
  const page = env.programsPage();
  await env.reply(env.lastRequest(), [A, B]);
  const sidebar = env.sidebar();
  await env.reply(env.lastRequest(), [A, B]);
  programView(page, A, [A, B]);
  return { env, page, sidebar };
}

function requestDirectory(env) {
  const request = useCompanyStore.getState().loadDirectory(api.companies);
  return { ...request, call: env.lastRequest() };
}

for (const newerContainsA of [true, false]) {
  const olderRows = newerContainsA ? [B] : [A, B];
  const newerRows = newerContainsA ? [A, B] : [B];
  const selected = newerContainsA ? A : null;

  for (const olderFinishesFirst of [true, false]) {
    const startOrder = newerContainsA ? "[B] → [A,B]" : "[A,B] → [B]";
    const completion = olderFinishesFirst ? "older first" : "newer first";
    test(`newest success wins: ${startOrder}, ${completion}`, async (t) => {
      const { env, page, sidebar } = await setup(t);
      const original = useCompanyStore.getState().directory;
      const older = requestDirectory(env).call;
      openSidebar(env, sidebar);
      const newer = env.lastRequest();
      assert.notEqual(newer, older);
      assert.equal(older.signal.aborted, false);
      assert.equal(newer.signal.aborted, false);

      if (olderFinishesFirst) {
        await env.reply(older, olderRows);
        assert.equal(newer.signal.aborted, false, "the older completion must not abort the pending newer read");
        assert.equal(useCompanyStore.getState().directory, original, "the committed revision must not advance");
        programView(page, A, [A, B]);
        await env.reply(newer, newerRows);
      } else {
        await env.reply(newer, newerRows);
        assert.equal(older.signal.aborted, true, "an older pending read is now obsolete");
        programView(page, selected, newerRows);
        await env.reply(older, olderRows);
      }

      programView(page, selected, newerRows);
      assert.equal(Boolean(item(sidebar, A)), newerContainsA);
      assert.ok(item(sidebar, B));
    });
  }
}

for (const terminal of ["503", "abort"]) {
  for (const olderFinishesFirst of [true, false]) {
    const completion = olderFinishesFirst ? "older success first" : "newer terminal event first";
    test(`fall back to an older successful candidate after newer ${terminal}, ${completion}`, async (t) => {
      const { env, page } = await setup(t);
      const older = requestDirectory(env);
      const newer = requestDirectory(env);
      const finishNewer = async () => {
        if (terminal === "abort") {
          newer.cancel();
          env.render();
          assert.equal(newer.call.signal.aborted, true);
          await env.reply(newer.call, { error: "session expired" }, 401);
        } else {
          await env.reply(newer.call, { error: "temporarily unavailable" }, 503);
          assert.equal(newer.call.signal.aborted, false);
        }
      };

      if (olderFinishesFirst) {
        await env.reply(older.call, [B]);
        programView(page, A, [A, B]);
        assert.equal(newer.call.signal.aborted, false);
        await finishNewer();
      } else {
        await finishNewer();
        assert.equal(older.call.signal.aborted, false);
        programView(page, A, [A, B]);
        await env.reply(older.call, [B]);
      }

      programView(page, null, [B]);
    });
  }
}

for (const olderFinishesFirst of [true, false]) {
  const completion = olderFinishesFirst ? "Assets first" : "sidebar first";
  test(`a pending Assets GET cannot undo switching to B and opening sidebar, ${completion}`, async (t) => {
    const env = fixture(t);
    localStorage.setItem("artex_token", session);
    env.visit(assets);
    const sidebar = env.sidebar();
    await env.reply(env.lastRequest(), [A, B]);
    item(sidebar, A).props.onSelect();
    env.render();
    // Complete a revalidation here if selection initiates one.
    for (const call of env.calls.filter((call) => call.path === directoryPath && !call.replied && !call.signal.aborted))
      await env.reply(call, [A, B]);
    assertStored(A);

    const page = env.assetsPage();
    const older = env.lastRequest();
    openSidebar(env, sidebar);
    item(sidebar, B).props.onSelect();
    env.render();
    const newer = env.lastRequest();
    assert.notEqual(newer, older);
    assertStored(B);

    if (olderFinishesFirst) {
      await env.reply(older, [A]);
      assert.equal(newer.signal.aborted, false);
      assertStored(B);
      committed([A, B]);
      await env.reply(newer, [B]);
    } else {
      await env.reply(newer, [B]);
      assert.equal(older.signal.aborted, true);
      await env.reply(older, [A]);
    }

    assertStored(B);
    committed([B]);
    assert.equal(browser.location.pathname, assets);
    assert.equal(browser.location.search, "");
    assert.ok(page.find((node) => node.props["aria-label"] === "Delete program Program B"));
    assert.equal(
      page.find((node) => node.props["aria-label"] === "Delete program Program A"),
      undefined,
    );
  });
}

test("unmount cancels only its own read and preserves the shared directory", async (t) => {
  const { env, page, sidebar } = await setup(t);
  openSidebar(env, sidebar);
  const own = env.lastRequest();
  const other = requestDirectory(env).call;
  sidebar.unmount();

  assert.equal(own.signal.aborted, true);
  assert.equal(other.signal.aborted, false);
  programView(page, A, [A, B]);
  await env.reply(own, { error: "session expired" }, 401);
  assert.equal(other.signal.aborted, false);
  programView(page, A, [A, B]);
  await env.reply(other, [B]);
  programView(page, null, [B]);
});

test("a newer successful sidebar read blocks a late 401 from a superseded request", async (t) => {
  const { env, page, sidebar } = await setup(t);
  const old = requestDirectory(env).call;
  openSidebar(env, sidebar);
  const newer = env.lastRequest();
  await env.reply(newer, [A, B]);
  assert.equal(old.signal.aborted, true);
  assert.equal(newer.signal.aborted, false);
  await env.reply(old, { error: "session expired" }, 401);
  programView(page, A, [A, B]);
});

test("an older 401 cannot redirect while the newer directory is pending", async (t) => {
  const { env, page, sidebar } = await setup(t);
  const old = requestDirectory(env).call;
  openSidebar(env, sidebar);
  const newer = env.lastRequest();
  await env.reply(old, { error: "session expired" }, 401);
  programView(page, A, [A, B]);
  assert.equal(newer.signal.aborted, false);
  await env.reply(newer, [A, B]);
  programView(page, A, [A, B]);
});

test("a current directory 401 still clears the session", async (t) => {
  const { env } = await setup(t);
  const current = requestDirectory(env).call;
  await env.reply(current, { error: "session expired" }, 401);
  assert.equal(browser.location.pathname, "/login");
  assert.equal(localStorage.getItem("artex_token"), null);
});

test("replacing a sidebar read does not publish an older candidate in the cleanup gap", async (t) => {
  const { env, page, sidebar } = await setup(t);
  sidebar.unmount();
  const old = requestDirectory(env);
  const next = env.sidebar();
  const pending = env.lastRequest();
  await env.reply(old.call, [B]);
  openSidebar(env, next);
  assert.ok(pending.signal.aborted);
  await new Promise(setImmediate);
  env.render();
  programView(page, A, [A, B]);
  const replacement = env.lastRequest();
  assert.equal(replacement.signal.aborted, false);
  await env.reply(replacement, [A, B]);
  programView(page, A, [A, B]);
});
