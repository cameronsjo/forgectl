## Why

In an Obsidian vault, `> [!tip]-` is a callout that starts closed and `> [!tip]+` one that starts open. The reader accepts both signs and then ignores them, so a note that hides its long asides shows every one in full. Tracking: cameronsjo/forgectl#885 (item 1).

## What Changes

- In a vault root, a callout with a fold sign renders as a native `<details>` with the callout's icon, title and tint.
- A callout with no fold sign, and every callout in a docs root, renders as before.

## Capabilities

### Modified Capabilities

- `docs-reader`: foldable callouts.

## Impact

- `internal/docs` (new `calloutfold.go`), the shell template's CSS, and `svg-panzoom.js`.
- No change to the sanitizer policy, the Content-Security-Policy, `docs check` or any JSON output.
