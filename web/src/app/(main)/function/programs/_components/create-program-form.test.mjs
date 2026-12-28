import { createElement } from "react";

import { renderToStaticMarkup } from "react-dom/server";

import { CreateProgramForm, readProgramInput } from "./create-program-form.tsx";
import assert from "node:assert/strict";
import { test } from "node:test";

test("program creation shows only the two required, labelled fields and a deliberate submit", () => {
  const unexpected = () => assert.fail("Rendering must not trigger a write or navigation");
  const props = { busy: false, error: "Name already exists", onCreate: unexpected, onCancel: unexpected };
  const markup = renderToStaticMarkup(createElement(CreateProgramForm, props));
  const controls = Array.from(markup.matchAll(/<(?:input|textarea)\b[^>]*id="([^"]*)"[^>]*name="([^"]*)"[^>]*>/g));
  assert.deepEqual(
    controls.map((control) => control[2]),
    ["name", "source_document"],
  );
  for (const [control, id, name] of controls) {
    assert.match(control, / required=""/);
    const label = name === "name" ? "Program name" : "Rules text";
    assert.ok(markup.includes(`for="${id}">${label}</label>`));
  }
  assert.equal(Array.from(markup.matchAll(/type="submit"/g)).length, 1);
  assert.match(markup, /<button[^>]+type="submit"[^>]*>Create program<\/button>/);
  assert.match(markup, /<button[^>]+type="button"[^>]*>Cancel<\/button>/);
  assert.match(markup, /role="alert"[^>]*>Name already exists/);
  const saving = renderToStaticMarkup(createElement(CreateProgramForm, { ...props, busy: true }));
  assert.match(saving, /<fieldset disabled=""/);
  assert.match(saving, /<button[^>]+type="submit" disabled=""/);
});

test("program input trims the name but keeps the original rules", () => {
  const rules = "  Первая строка\n\nhttps://example.invalid/rules\n";
  const name = "📝".repeat(255);
  assert.deepEqual(readProgramInput(`\u0085${name}\u2003`, rules), { input: { name, source_document: rules } });
});

test("invalid name or rules cannot produce an input to save", () => {
  for (const [name, rules, field] of [
    ["\u0085\u2003", "Rules", "name"],
    ["☑️".repeat(128), "Rules", "name"],
    ["Program\0", "Rules", "name"],
    ["Program", "\u0085\n", "source_document"],
    ["Program", "Rules\0", "source_document"],
    ["Program", "Rules\ud800", "source_document"],
  ]) {
    const result = readProgramInput(name, rules);
    assert.ok("issue" in result);
    assert.equal(result.issue.field, field);
  }
});

test("the unchanged visible paste saves the original line endings, and changed rules save the edited text", () => {
  const pasted = "  Первая строка\r\n\rВторая строка\r";
  const displayed = "  Первая строка\n\nВторая строка\n";
  const edited = "  Первая строка\n\nИзменённая строка\n";
  assert.deepEqual(readProgramInput("Program", displayed, pasted), {
    input: { name: "Program", source_document: pasted },
  });
  assert.deepEqual(readProgramInput("Program", edited, pasted), {
    input: { name: "Program", source_document: edited },
  });
});
