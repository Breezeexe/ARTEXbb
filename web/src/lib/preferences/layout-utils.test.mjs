import { LayoutBootScript } from "../../scripts/layout-boot.tsx";
import { readPreferenceAttribute } from "./layout-utils.ts";
import { PREFERENCE_DEFAULTS } from "./preferences-config.ts";
import assert from "node:assert/strict";
import test from "node:test";
import { runInNewContext } from "node:vm";

test("layout boot ignores legacy themes and still restores unrelated preferences", () => {
  for (const mode of ["light", "system"]) {
    const attributes = new Map([
      ["data-theme-mode", "dark"],
      ["data-theme-preset", "default"],
    ]);
    const documentElement = {
      style: { colorScheme: "dark" },
      classList: { toggle: () => undefined },
      setAttribute: (name, value) => attributes.set(name, value),
    };
    runInNewContext(LayoutBootScript().props.dangerouslySetInnerHTML.__html, {
      document: { documentElement, cookie: `theme_mode=${mode}; theme_preset=neon; font=%; content_layout=%63entered` },
      window: { matchMedia: () => ({ matches: false }) },
    });
    assert.equal(attributes.get("data-theme-mode"), "dark");
    assert.equal(attributes.get("data-theme-preset"), "default");
    assert.equal(documentElement.style.colorScheme, "dark");
    assert.equal(attributes.get("data-font"), PREFERENCE_DEFAULTS.font);
    assert.equal(attributes.get("data-content-layout"), "centered");
  }
});

test("missing and retired layout choices restore the initial preference in the DOM and the store", () => {
  for (const raw of [null, "", "retired"]) {
    const attributes = new Map([["data-navbar-style", raw]]);
    const root = {
      getAttribute: (name) => attributes.get(name) ?? null,
      setAttribute: (name, value) => attributes.set(name, value),
    };
    const style = readPreferenceAttribute(root, "data-navbar-style", ["sticky", "scroll"], "sticky");
    assert.equal(style, "sticky");
    assert.equal(attributes.get("data-navbar-style"), style);
  }
});

test("valid persisted choices take precedence without rewriting the DOM", () => {
  const root = { getAttribute: () => "scroll", setAttribute: () => assert.fail("unexpected write") };
  assert.equal(readPreferenceAttribute(root, "data-navbar-style", ["sticky", "scroll"], "sticky"), "scroll");
});
