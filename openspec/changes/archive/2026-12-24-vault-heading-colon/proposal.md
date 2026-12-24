## Why

Obsidian replaces a colon with a space when it writes a link to a heading, so a link to `## Step 1: Install` reads `[[Note#Step 1 Install]]`. The reader compares punctuation as written, so it marks that link broken and `docs check` reports `broken_anchor`. Tracking: cameronsjo/forgectl#885 (item 2).

Obsidian's published API types document the rule: `stripHeadingForLink` "prepares headings for linking", and its example turns `foo:#|^…bar` into `foo bar`.

## What Changes

- In a vault root, a heading link that matches no heading as written or as rendered also matches a heading that differs only by a colon where the other has a space.
- All other punctuation, and every link in a docs root, matches as before.

## Capabilities

### Modified Capabilities

- `docs-reader`: colons in vault heading links.

## Impact

- `matchFragment` in `internal/docs/links.go`, which the reader, backlinks and `docs check` share. `docs check` reports fewer `broken_anchor` findings; its JSON shape does not change.
