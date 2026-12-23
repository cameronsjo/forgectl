## Why

`env set` escaped every `$` in a double-quoted value, and python-dotenv keeps that backslash, so `it's 5$` read back as `it's 5\$`. A multi-line value was written with a `\n` escape that bash does not decode. Rotating `KEY="old" # rotate quarterly` deleted the comment without a word.

Tracking: cameronsjo/forgectl#1694, cameronsjo/forgectl#1695.

## What Changes

- `env set` picks the form that forgectl, bash and python-dotenv all read back unchanged, where one exists. It escapes `$` only when bash would expand it, writes a line break as a line break (except in a file with CRLF lines), and double-quotes a value whose backslashes python-dotenv would misread.
- Values with no such form keep the reading forgectl and bash agree on. `docs/commands/env.md` lists them.
- `env set` keeps the comment after a quoted value, and quotes the new value so the comment stays one.
- The decoder is unchanged, so every file already on disk reads as it did.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `env`: two new requirements, on how a new value is written and on trailing comments.

## Impact

- `internal/env/document.go`.
- A multi-line value now spans several lines in the file. Node's `dotenv` reads a value with `\\` or a trailing `\` with its backslashes doubled, because it does not decode them in double quotes.
- Docs: `docs/commands/env.md`, `CONTRIBUTING.md`.
