## Why

`docs search` finds text from a terminal, but the reader itself can only filter doc titles. Someone reading in the browser has to leave the page to find where something is written. This is the server half of cameronsjo/forgectl#446. Tracking: cameronsjo/forgectl#584.

## What Changes

- `docs serve` answers `GET /api/search?q=` with full-text hits from the ripgrep search core `docs search` uses, one JSON object per query.
- Each hit carries the slug of the nearest heading above it and a ready link, so a result opens at its section.
- The sidebar's filter box also searches text: hits appear in a pane above the doc tree. `/` focuses the box.
- The route runs a bounded number of searches at once, each under a deadline, and answers only the reader's own page.

## Capabilities

### Modified Capabilities

- `docs-reader`: a search route on the server and a results pane in the page.

## Impact

- `internal/docs` (new `searchapi.go`; `Heading` gains its source line), `internal/docscli/docs_serve.go`, the shell template, and one new script asset.
- `scripts/verify-docs-search.mjs` checks the pane in a browser.
- No Content-Security-Policy change, no inline script, and no new flag or config key.
- `docs search` and its JSON are unchanged.
