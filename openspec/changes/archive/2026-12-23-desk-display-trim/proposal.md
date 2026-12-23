## Why

The desk UI/UX review (`docs/research/2026-11-22-desk-ux-deep-dive.md`) left display items open. The dashboard counts what waits three times, spends its header on version and host, and cuts the age after "unchanged since queued". Its timeline panel repeats the queue until something finishes. The run view lists raw `key=value` lines. `desk ui` offers keys an ask refuses, cuts titles early and shows raw markdown (#1490). A changed item shows two hashes and nothing about what changed (#1486). The operator chose the "trim" direction for the first view on 2026-11-22.

## What Changes

- The header holds the one waiting count, marked `◌` as in the queue rows. Version and host leave the dashboard. The window title uses `◌` too.
- The focus panel draws the sha256 on its own row, or beside the name when the window has no row to spare, so no window that ran `y` before stops doing so.
- A queue row for an item that has not run ends in its WHAT instead of an empty bar.
- The timeline panel is one line until an item finishes or is skipped, and the queue may use the room.
- The run view shows a desk run's events in plain words; `o` shows them as written.
- `desk ui` offers only the response keys the selected ask takes, gives titles the row's width, names scripts as the dashboard does, and renders bold text and links in steps.
- The desk records an item's line count when its hash is fixed and when it is skipped as changed, and the focus panel shows both.

## Impact

- `internal/tui`, `internal/desk` (two optional meta fields), `internal/runview`; their tests and goldens.
- `docs/commands/desk.md`.
- Issues: #1486, #1490.
