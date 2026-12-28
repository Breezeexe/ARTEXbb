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

test("wrong program or document in a local API response cannot populate the editor", async (t) => {
  const doc = { id: 7, company_id: 1, title: "Заметки", revision: 1, markdown: "Private" };
  t.mock.method(globalThis, "fetch", async (path) => Response.json(path.endsWith("documents") ? [doc] : doc));
  const { signal } = new AbortController();
  await assert.rejects(documentApi.get(2, 7, signal));
  await assert.rejects(documentApi.get(1, 8, signal));
  await assert.rejects(documentApi.list(2, signal));
  assert.deepEqual(await documentApi.get(1, 7, signal), doc);
});
