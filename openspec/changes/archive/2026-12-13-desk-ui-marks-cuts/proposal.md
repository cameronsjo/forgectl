## Why

`forgectl desk ui` drew every frame through one `MaxWidth` clip, which cut long lines at the right edge with no sign. A script's full sha256 lost its last characters and still looked whole, and at 66 columns the snooze prompt hid its fourth choice. The dashboard already wraps or marks its cuts with `…` (CAM-1140).

## What Changes

- Every `desk ui` line too wide for the window is cut so it ends in `…`; nothing is clipped silently.
- A script's sha256 in the details pane wraps onto further lines in equal chunks (64, 32, 16 or 8 characters, as the dashboard draws one) and is never cut.
- The snooze and mark-done prompts wrap between choices onto a second line, so every choice stays on screen.
- The dashboard's rendering is unchanged.

## Impact

- `internal/tui/desk_asks.go`: `fitWidth`, `askHashLines`, `promptLines`; the read-only note in the script details wraps.
- Tests: `internal/tui/desk_asks_cut_test.go` at 66 and 120 columns.
- Docs: `docs/commands/desk.md` (`forgectl desk ui`).
- Issue: CAM-1140.
