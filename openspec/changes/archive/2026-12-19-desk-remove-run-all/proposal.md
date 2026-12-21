## Why

The desk dashboard's `a` key runs every waiting item on screen after one prompt. It needed paging, a refusal when the window is too small, and a re-check on `y`, because one keypress approved several scripts. Once `y` moved the cursor to the next waiting item (#1480), approving a list one by one costs one key per item and shows each item's WHAT, WHY and short hash in the focus panel first. The operator ruled on 2026-11-22 to remove `a` and its prompt (#1482).

## What Changes

- **BREAKING** The dashboard no longer has an `a` (run all) key, its prompt, or its footer hint.
- The "Run all refuses where y would" requirement goes away.
- `run_by` `dashboard` now means `y` only.

## Impact

- `internal/tui`: key table, footer gating, confirm prompt and model code for `a`; their tests and goldens.
- `docs/commands/desk.md`: the key table and the lines that mention `a`.
- Issue: #1482.
