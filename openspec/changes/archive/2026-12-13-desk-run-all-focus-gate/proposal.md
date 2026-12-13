## Why

In the desk dashboard, `y` runs an item only when the frame on screen shows its short sha256, WHAT and WHY (`focusShownFor`). `a` (run all) only checked that each full hash fits under its prompt. In a short window `y` refused an item while `a` still offered and ran the same item, so the window-size guard that protects `y` did not protect `a`.

Tracking: CAM-1130.

## What Changes

- `a` applies `y`'s visibility test to every item it would run, each measured with the cursor on that item's row. If any item fails, `a` shows one line, `not run: enlarge the window to see each item's sha256, what and why`, and opens no prompt.
- The footer leaves `a` out while that test fails.
- `y` and the `a` prompt itself are unchanged. No new confirm step or screen.

## Capabilities

### Modified Capabilities

- `desk`: adds the requirement "Run all refuses where y would".

## Impact

- `internal/tui/desk_model_unix.go`, `internal/tui/desk_frame.go`, and their tests.
- `docs/commands/desk.md`.
