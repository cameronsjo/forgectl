## Why

When a TTY item run from the desk dashboard fails, a herdr-app terminal shows a banner saying forgectl itself "stopped unexpectedly", with buttons to restart it. The dashboard has not stopped: it goes on to run the next item. The banner offers to restart a healthy process, and it hides what actually happened, which is one item exiting non-zero.

The dashboard never sends `state=error` for an item. Two gaps let something else hold the terminal's status. On a host that takes only the root record (herdr-core, herdr-app), a forgectl command run by the item writes into the one record the dashboard owns, and when that command fails its `error` report has `app=forgectl`. After the item ends, the dashboard re-sends its waiting count, but with nothing waiting it sends nothing, so that `error` stays.

Tracking: CAM-2783 (forgectl#1615).

## What Changes

- While a TTY item has the terminal, the dashboard reports `working`, `<item> running`.
- A TTY item that exits non-zero is reported as the item's outcome: `blocked` with no kind, `<item>: exit <rc> · log <path>`. It is never `state=error`. The report lasts until the next TTY item starts or the dashboard exits. While items wait, it follows the waiting count.
- When a TTY item ends, the dashboard always re-asserts its record. With nothing waiting and no failure to report, it sends `clear`.
- A forgectl process inside a desk item (`FORGECTL_DESK_ITEM` set) writes no OSC 7501 on a root-record host. With an id'd record it still reports.
- The dashboard's own crash (a panic, whether the TUI recovered it or it is still unwinding) reports `error`, `desk stopped unexpectedly`. Every other return clears the row, as before.

## Capabilities

### Modified Capabilities

- `desk`: the dashboard's OSC 7501 row.

## Impact

- `internal/cli/desk_signal_unix.go`, `internal/cli/desk_unix.go`, `internal/tui/desk_model_unix.go`, `internal/progstatus/progstatus.go`, and their tests.
- `docs/commands/desk.md`, `docs/commands/workflow.md`.
