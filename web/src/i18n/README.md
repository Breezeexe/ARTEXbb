# English interface

[Deutsch](README.de.md)

ARTEX BB always displays its interface in English. It does not read the browser's
language settings or the legacy `artex.locale` preference. The document uses
`lang="en"` and left-to-right layout. Use `intlLocale` for locale-aware date and
number formatting.

Use `t(label, vars)` for English UI labels with optional `{name}` placeholders.
User content, including documents and chat messages, stays in the author's
language. Substitution does not change punctuation, whitespace or links in that
content.

Run `npm run test:i18n` from `web/` to test the English UI locale and substitution
rules. The command also checks the dictionaries in `locales/`, which are
retained from the upstream project but not loaded by ARTEX BB.

## Dictionary credits

The initial Simplified Chinese dictionary reuses Chinese wording from this
repository's parent of commit `e233c02` (the English translation migration), with
additional translations for current functionality and normalized UI terminology.
This only localizes interface text; backend data, user content, model responses,
protocol identifiers and tool output are not rewritten.

The Vietnamese dictionary was translated from the English source keys by a
native Vietnamese speaker, with terminology normalized to the terms Vietnamese
security practitioners use. It has the same interface-only scope.

The Spanish dictionary was translated from the English source keys, using the
neutral international Spanish used in security and IT tooling. It has the same
interface-only scope.
