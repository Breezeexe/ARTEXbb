import { documentApi } from "@/lib/program-documents";
import { ownsDocumentRoute, ownsProgramRoute, programRoute, selectDocument, selectProgram } from "@/lib/program-route";

import assert from "node:assert/strict";
import test from "node:test";

test("document links require one explicit owner and cannot inherit a policy or follow a program switch", (t) => {
  for (const search of [
    "document=1",
    "document=new",
    "company=1&document=",
    "company=1&document=0",
    "company=1&document=9007199254740992",
    "company=1&document=1&document=2",
    "company=1&policy=1&document=2",
  ]) {
    assert.equal(programRoute(search), null, search);
  }

  const location = new URL("https://app.test/function/programs?company=1&policy=7");
  function navigate(_state, _title, url) {
    location.href = url.href;
  }
  globalThis.window = Object.assign(new EventTarget(), {
    location,
    history: { pushState: navigate, replaceState: navigate },
  });
  t.after(() => {
    delete globalThis.window;
  });
  selectDocument(1, "new");
  assert.ok(ownsDocumentRoute(1, "new"));
  assert.equal(ownsProgramRoute(1, null), false);
  selectDocument(1, 23);
  assert.equal(location.search, "?company=1&document=23");
  assert.ok(ownsDocumentRoute(1, 23));
  selectProgram(2);
  assert.equal(location.search, "?company=2");
  assert.equal(ownsDocumentRoute(1, 23), false);
});

function programsLocation(t) {
  const location = new URL("https://app.test/function/programs");
  globalThis.window = { location };
  t.after(() => {
    delete globalThis.window;
  });
  return location;
}

test("wrong program or document in a local API response cannot populate the editor", async (t) => {
  const location = programsLocation(t);
  const doc = { id: 7, company_id: 1, title: "Заметки", revision: 1, markdown: "Private" };
  t.mock.method(globalThis, "fetch", async (path) => Response.json(path.endsWith("documents") ? [doc] : doc));
  const { signal } = new AbortController();
  location.search = "?company=2&document=7";
  await assert.rejects(documentApi.get(2, 7, signal), { status: 502 });
  location.search = "?company=1&document=8";
  await assert.rejects(documentApi.get(1, 8, signal), { status: 502 });
  location.search = "?company=2";
  await assert.rejects(documentApi.list(2, signal), { status: 502 });
  location.search = "?company=1&document=7";
  assert.deepEqual(await documentApi.get(1, 7, signal), doc);
});

test("an obsolete editor cannot send requests for a different selection, even before unmount", async (t) => {
  const location = programsLocation(t);
  const fetch = t.mock.method(globalThis, "fetch", async () => Response.json({}, { status: 404 }));
  const { signal } = new AbortController();
  const input = { title: "Заметки", markdown: "Правки", expected_revision: 1 };
  const canceled = { name: "AbortError" };
  location.search = "?company=1&document=8";
  await assert.rejects(documentApi.update(1, 7, input, signal), canceled);
  await assert.rejects(documentApi.download(1, 7, signal), canceled);
  await assert.rejects(documentApi.create(1, input, signal), canceled);
  location.search = "?company=2&document=7";
  await assert.rejects(documentApi.update(1, 7, input, signal), canceled);
  location.search = "?company=1&company=2&document=7";
  await assert.rejects(documentApi.get(1, 7, signal), canceled);
  location.pathname = "/dashboard";
  await assert.rejects(documentApi.update(1, 7, input, signal), canceled);
  assert.equal(fetch.mock.callCount(), 0);
});
