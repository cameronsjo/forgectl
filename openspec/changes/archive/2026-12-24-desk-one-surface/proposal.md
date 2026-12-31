## Why

An operator with one ask and one script waiting needed two programs open. `desk ui` listed a waiting script and then sent the operator to the dashboard to run it, and the dashboard showed no asks.

Tracking: cameronsjo/forgectl#1481. The owner chose the dashboard as the one surface on 2026-12-24.

## What Changes

- The dashboard lists the open asks in its queue, and `d`, `r`, `l` and `s` answer the selected one.
- `y` never does anything to an ask. Approving a script stays only on the dashboard, with the same hash check, on-screen rule and one-second landing guard.
- `desk ui` stays as an alias of the dashboard. Its own view is removed.
- **Changed:** snoozed, answered and withdrawn asks, which `desk ui` listed, are no longer on a terminal screen. `desk asks --all` and `desk serve` show them.
- **Changed:** `enter` confirms an ask marked done; `d` or `y` did in `desk ui`.

Not in this change: a bell or notification for an arriving ask, asks held on a remote asks host, and asks on the timeline.

## Capabilities

### Modified Capabilities

- `desk`: the dashboard lists and answers asks; `desk ui` is an alias.

## Impact

- `internal/tui` (the asks view's model is removed), `internal/cli/desk_ui_unix.go`, `internal/cli/desk_unix.go`, `docs/commands/desk.md`, the bundled skill.
- `internal/desk` is unchanged.
