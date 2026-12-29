import { credentialsTabReducer, initialCredentialsTabState } from "./credentials-tab.reducer.ts";
import assert from "node:assert/strict";
import test from "node:test";

const row = { id: 1, task_id: 7, source: "user", has_password: true };
const loaded = (state, items) => credentialsTabReducer(state, { type: "listLoaded", taskId: "7", items });

test("an unchanged poll keeps the same state; a changed one or a recovery does not", () => {
  const s = loaded(initialCredentialsTabState, [row]);
  assert.equal(loaded(s, [structuredClone(row)]), s);
  assert.equal(loaded(s, []).items.length, 0);
  const failed = credentialsTabReducer(s, { type: "failed", operation: "load" });
  assert.equal(loaded(failed, [row]).error, null);
});

test("reopening lists only safe references for the requested task even if the response carries older fields", () => {
  const old = {
    ...row,
    domain: "bb31-domain-fixture.invalid",
    username: "bb31-username-fixture",
    password: "bb31-password-fixture",
    note: "bb31-note-fixture",
  };
  const foreign = { ...old, id: 2, task_id: 8 };
  const malformed = { ...old, id: "bb31-unsafe-id-fixture" };
  const s = loaded(initialCredentialsTabState, [old, foreign, malformed]);
  assert.deepEqual(s.items, [{ id: 1, source: "user", has_password: true }]);
  assert.equal(loaded(s, [{ ...row, has_password: false }]).items[0].has_password, false);
});

test("submitting clears all entered authorization data before a failed result", () => {
  const editing = credentialsTabReducer(initialCredentialsTabState, {
    type: "formFieldChanged",
    patch: {
      domain: "bb31-domain-fixture.invalid",
      username: "bb31-username-fixture",
      password: "bb31-password-fixture",
      note: "bb31-note-fixture",
    },
  });
  const saving = credentialsTabReducer(editing, { type: "request/started", key: "add" });
  const failed = credentialsTabReducer(saving, {
    type: "failed",
    operation: "add",
    error: "bb31-response-message-fixture",
  });
  assert.deepEqual(saving.form, initialCredentialsTabState.form);
  assert.deepEqual(failed.form, initialCredentialsTabState.form);
  assert.equal(failed.error, "add");
  assert.doesNotMatch(JSON.stringify(failed), /bb31-/);
});
