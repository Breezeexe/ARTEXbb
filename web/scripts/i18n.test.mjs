import ts from "typescript";

import { duplicateDictionaryKeys, literalTranslationKeys, preservesFormatting } from "./i18n-keys.mjs";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import vm from "node:vm";

test("literal translation keys use TypeScript escapes and allow comments before the key", () => {
  const source = String.raw`
    t('Caf\u00e9');
    t("Save\x21");
    t(/* translators */ "Open");
  `;
  assert.deepEqual(literalTranslationKeys("labels.ts", source), ["Café", "Save!", "Open"]);
});

test("TSX checks static templates and nested calls but skips examples, methods and dynamic keys", () => {
  const source = `
    // t("Removed")
    const example = 't("Example")';
    other.t("Method");
    t("Prefix " + suffix);
    t(\`Count \${n}\`);
    const view = <p>{t(\`Ready\`)}{t(key, { label: t("Name") })}</p>;
  `;
  assert.deepEqual(literalTranslationKeys("view.tsx", source), ["Ready", "Name"]);
});

test("duplicate dictionary keys are reported once, including equivalent JSON escapes", () => {
  const source = String.raw`{
    "Save": "one", "Save": "two", "Save": "three",
    "Café": "one", "Caf\u00e9": "two"
  }`;
  assert.deepEqual(duplicateDictionaryKeys("fr.json", source), ["Save", "Café"]);
});

test("only top-level dictionary keys count, regardless of repeated values or nested names", () => {
  const source = '{"Name": "Save", "name": "Save", "Nested": {"Name": "Save"}}';
  assert.deepEqual(duplicateDictionaryKeys("fr.json", source), []);
});

test("translations can reorder intact formatting spans and retain literal angle brackets", () => {
  const key = "<b>Open</b> <code>File</code>";
  assert.ok(preservesFormatting(key, "<code>Fichier</code> <b>Ouvrir</b>"));
  assert.ok(preservesFormatting(key, "<b>Ouvrir</b>\n<code>Fichier</code>"));
  assert.ok(preservesFormatting("Size < 10", "Taille < 10"));
});

test("translations must keep each formatting span intact", () => {
  const key = "<b>Open</b> <code>File</code>";
  for (const value of [
    "Ouvrir <code>Fichier</code>",
    "<b>Ou\nvrir</b> <code>Fichier</code>",
    "<b>Ouvrir</b> <b>Fichier</b>",
    "<b>Ouvrir</code> <code>Fichier</b>",
    "<b>Ouvrir <code>Fichier</code></b>",
    "<b>Ouvrir</b> <code>Fichier</code></b>",
  ]) {
    assert.equal(preservesFormatting(key, value), false, value);
  }
  assert.equal(preservesFormatting("<b>One</b> <b>Two</b>", "<b>Un et deux</b>"), false);
});

const sourceURL = new URL("../src/i18n/index.ts", import.meta.url);
const code = ts.transpileModule(readFileSync(sourceURL, "utf8"), {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
}).outputText;

function load(browser) {
  const context = { exports: {} };
  if (browser) {
    const { language, saved = null, blocked = false } = browser;
    context.document = { documentElement: { lang: "en", dir: "ltr" } };
    context.window = {
      navigator: { language, languages: [language] },
      localStorage: {
        getItem(key) {
          if (blocked) throw new Error("Storage blocked");
          return key === "artex.locale" ? saved : null;
        },
      },
    };
  }
  vm.runInNewContext(code, context, { filename: "i18n/index.js" });
  return { api: context.exports, root: context.document?.documentElement };
}

test("static prerender uses the same English locale", () => {
  const { api } = load();
  assert.equal(api.t("Preferences"), "Preferences");
  assert.equal(api.locale, "en");
  assert.equal(api.intlLocale, "en-US");
  assert.equal(api.direction, "ltr");
});

test("UI remains English regardless of the browser language or saved preference", () => {
  for (const browser of [
    { language: "ru-RU", saved: "fr" },
    { language: "fr-FR" },
    { language: "fr-FR", blocked: true },
  ]) {
    const { api, root } = load(browser);
    assert.equal(api.t("Preferences"), "Preferences");
    assert.equal(api.t("{count} tasks", { count: 3 }), "3 tasks");
    assert.equal(api.locale, "en");
    assert.equal(api.intlLocale, "en-US");
    assert.equal(api.direction, "ltr");
    assert.equal(root.lang, "en");
    assert.equal(root.dir, "ltr");
  }
});

test("English labels preserve user text, newlines and links in substitutions", () => {
  const { api } = load({ language: "ru-RU", saved: "fr" });
  const title = "Первая строка\n[Ссылка](https://example.test/путь) {count}";
  assert.equal(api.t('Select conversation "{title}"', { title }), `Select conversation "${title}"`);
});

test("unknown labels and missing or inherited substitutions remain literal", () => {
  const { api } = load({ language: "ru-RU" });
  for (const label of ["Unknown label", "constructor", "toString", "__proto__"]) {
    assert.equal(api.t(label), label);
  }
  assert.equal(api.t("Task #{id}"), "Task #{id}");
  assert.equal(api.t("{count} tasks", Object.create({ count: 3 })), "{count} tasks");
});
