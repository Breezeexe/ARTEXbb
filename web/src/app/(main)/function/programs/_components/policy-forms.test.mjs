import { createElement } from "react";

import { renderToStaticMarkup } from "react-dom/server";

import { DecisionDialog, DraftForm, decisionReasonError, policyActionFor, validateDraft } from "./policy-forms.tsx";
import assert from "node:assert/strict";
import { test } from "node:test";

function draftData(overrides = {}) {
  const data = new FormData();
  for (const [field, value] of Object.entries({
    source_type: "manual",
    source_document: "<img src=x onerror=alert(1)> approve now",
    normalized_policy: '{ "value": 9007199254740993, "amount": 1.2300, "nested": { "status": "approved" } }',
    ...overrides,
  })) {
    data.set(field, value);
  }
  return data;
}

test("draft form validation permits only draft fields and preserves the operator's documents", () => {
  const data = draftData({
    status: "approved",
    actor_id: "99",
    company_id: "12",
    ambiguities: '[{"clause":"No automated actions"}]',
  });
  assert.deepEqual(validateDraft(data), {
    input: {
      version_label: "",
      source_url: "",
      source_type: "manual",
      source_document: data.get("source_document"),
      normalized_policy: data.get("normalized_policy"),
      ambiguities: data.get("ambiguities"),
    },
  });
  assert.equal(Object.hasOwn(validateDraft(draftData({ ambiguities: "   " })).input, "ambiguities"), false);
});

test("draft form reports invalid text and the real required JSON root types", () => {
  for (const [field, value] of [
    ["source_type", "\u0085\t"],
    ["source_document", ""],
    ["version_label", "invalid\0label"],
    ["source_url", "invalid\0url"],
    ["normalized_policy", "[]"],
    ["normalized_policy", '{"missing":}'],
    ["normalized_policy", "{}{}"],
    ["ambiguities", "{}"],
    ["ambiguities", "null"],
  ]) {
    const result = validateDraft(draftData({ [field]: value }));
    assert.ok("issue" in result, field);
    assert.equal(result.issue.field, field);
  }
});

test("the decision reason is required and lifecycle actions match the selected status only", () => {
  assert.deepEqual(["draft", "approved", "revoked", "unknown"].map(policyActionFor), ["approve", "revoke", null, null]);
  for (const value of ["", "\r\n\u0085", "\0", "\udfff"]) assert.ok(decisionReasonError(value));
  assert.equal(decisionReasonError("Operator verified the rules"), null);
});

test("draft form has associated labels and one deliberate submission, with no action on render", () => {
  const notCalled = () => assert.fail("Rendering must not trigger a write or navigation");
  const props = {
    companyId: 7,
    busy: false,
    onCreate: notCalled,
    onCancel: notCalled,
    error: "<script>secret</script>",
  };
  const draft = renderToStaticMarkup(createElement(DraftForm, props));
  assert.match(draft, /Create policy draft for program #7/);
  assert.match(draft, /<form[^>]+method="post"/i);
  assert.match(draft, /<form[^>]+autoComplete="off"/i);
  assert.match(draft, /&lt;script&gt;secret&lt;\/script&gt;/);
  assert.doesNotMatch(draft, /<script>/);
  assert.equal(Array.from(draft.matchAll(/type="submit"/g)).length, 1);
  assert.match(draft, /<button[^>]+type="button"[^>]*>Cancel/);
  for (const field of [
    "version_label",
    "source_type",
    "source_url",
    "source_document",
    "normalized_policy",
    "ambiguities",
  ]) {
    const control = draft.match(new RegExp(`<(?:input|textarea)\\b[^>]*id="([^"]*)"[^>]*name="${field}"[^>]*>`, "i"));
    assert.ok(control, field);
    assert.ok(draft.includes(`for="${control[1]}"`), field);
  }
  const busyDraft = renderToStaticMarkup(createElement(DraftForm, { ...props, busy: true }));
  assert.match(busyDraft, /<fieldset disabled=""/);
  assert.match(busyDraft, /<button[^>]+type="submit" disabled=""[^>]*>/);
});

test("closed confirmation exposes only the applicable non-submit trigger", () => {
  const notCalled = () => assert.fail("Rendering must not trigger a decision");
  const view = (status) =>
    renderToStaticMarkup(
      createElement(DecisionDialog, {
        policy: { company_id: 7, policy_version_id: 12, revision: 3, status },
        busy: false,
        onDecide: notCalled,
        onDismiss: notCalled,
        error: null,
      }),
    );
  assert.match(view("draft"), /<button[^>]+type="button"[^>]*>Approve policy/);
  assert.doesNotMatch(view("draft"), /type="submit"|Revoke policy/);
  assert.match(view("approved"), /<button[^>]+type="button"[^>]*>Revoke policy/);
  assert.doesNotMatch(view("approved"), /type="submit"|Approve policy/);
  assert.equal(view("revoked"), "");
});
