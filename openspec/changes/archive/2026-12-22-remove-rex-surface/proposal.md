## Why

herdr-core (`hc`) covers what the Rex backend did, so the Rex launch backend goes.

## What Changes

- **BREAKING** `surface launch --surface rex` is refused as an unknown surface name, and the refusal names `hc`.
- **BREAKING** The `[surface.rex]` table and its `binary_path` key are no longer read. A file that still has them loads.
- A saved worker reference naming Rex still decodes, and `surface list` shows it as no longer supported.
- The `REX_` environment scrub stays: forgectl can still be run from inside Rex.

## Impact

- Surfaces: `surface launch --surface`, `[surface.rex] binary_path`, `surface list` notes.
- Docs: `docs/configuration.md`, `docs/hosts.md`, `docs/herdr.md`, `README.md`, the bundled skill.
- No requirement in the specs was about Rex alone, so there is no REMOVED delta. One scenario named `--surface rex` and is rewritten.
- Related: cameronsjo/forgectl#1671, cameronsjo/forgectl#1564, cameronsjo/forgectl#1427.
