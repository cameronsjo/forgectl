## 1. Trust preflight

- [x] 1.1 Read the default claude and codex accounts under the session's `HOME`, with tests.
- [x] 1.2 Refuse Cf, Zl and Zp runes in `shellQuote`, with a test that the printed fix escapes them.
- [x] 1.3 Make the `.agents/skills` walk tests hermetic.
- [x] 1.4 Match pi `trust.json` keys as pi 1.7.0 does on Windows (either slash, any letter case), with an OS-independent test.

## 2. Docs

- [x] 2.1 `docs/herdr.md`: the session's `HOME` for the claude and codex default accounts.
- [x] 2.2 `docs/herdr.md`: how pi `trust.json` keys match on Windows.
