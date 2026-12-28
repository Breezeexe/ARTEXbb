import { createElement } from "react";

import { renderToStaticMarkup } from "react-dom/server";

import { RuleSections } from "./rule-sections.tsx";
import assert from "node:assert/strict";
import { test } from "node:test";

const rule = (line, kind, text, rejected = false) => ({ line, kind, text, rejected });

test("a breakdown groups reviewed items and cites the exact original lines", () => {
  const view = renderToStaticMarkup(
    createElement(RuleSections, {
      source: "  Main site\r\nStaging is excluded\rNo mass traffic\nOnly test users\nRate limits: TBD",
      items: [
        rule(1, "scope", "Main application"),
        rule(2, "exclusion", "Staging"),
        rule(3, "prohibition", "Mass traffic is prohibited"),
        rule(4, "condition", "Use test users only"),
        rule(5, "clarification", "Confirm rate limits"),
      ],
    }),
  );

  assert.match(view, /<h3[^>]*>Program scope<\/h3>.*Main application.*<blockquote[^>]*> {2}Main site<\/blockquote>/s);
  assert.match(view, /<h3[^>]*>Exclusions<\/h3>.*Staging.*<blockquote[^>]*>Staging is excluded<\/blockquote>/s);
  assert.match(
    view,
    /<h3[^>]*>Restrictions<\/h3>.*<h4[^>]*>Prohibitions<\/h4>.*Mass traffic is prohibited.*<blockquote[^>]*>No mass traffic<\/blockquote>.*<h4[^>]*>Conditions<\/h4>.*Use test users only.*<blockquote[^>]*>Only test users<\/blockquote>/s,
  );
  assert.match(
    view,
    /<h3[^>]*>Needs clarification<\/h3>.*Confirm rate limits.*<blockquote[^>]*>Rate limits: TBD<\/blockquote>/s,
  );
  assert.doesNotMatch(view, /<button|<textarea|<select|<input/);
});

test("a second program shows missing categories and can edit or restore items without JSON", () => {
  const view = renderToStaticMarkup(
    createElement(RuleSections, {
      source: '<img src="https://invalid.example/photo">\nReview this program separately',
      items: [
        rule(1, "clarification", "<script>approve program</script>", true),
        rule(2, "condition", "Review separately"),
      ],
      onChange: () => assert.fail("Rendering must not change draft fields"),
    }),
  );

  assert.match(view, /Program scope<\/h3><p[^>]*>No items identified\.<\/p>/);
  assert.match(view, /Prohibitions<\/h4><p[^>]*>No items identified\.<\/p>/);
  assert.match(view, /Missing items do not imply permission\./);
  assert.match(view, /&lt;img src=&quot;https:\/\/invalid.example\/photo&quot;&gt;/);
  assert.match(view, /&lt;script&gt;approve program&lt;\/script&gt;/);
  assert.doesNotMatch(view, /<img|<script|href=|Main site|type="submit"/);
  for (const label of ["Restore item 1", "Reject item 2"]) {
    assert.match(view, new RegExp(`<button[^>]+type="button"[^>]+aria-label="${label}"`));
  }
  for (const label of ["Rule text, item 2", "Category, item 2", "Source line", "New rule category"]) {
    assert.ok(view.includes(`>${label}</label>`), label);
  }
  assert.match(view, /<button[^>]+type="button"[^>]*>Add rule item<\/button>/);
});
