## Why

A Claude Code session left idle for hours still holds several hundred megabytes. Closing it by hand means finding its pane, quitting, and remembering to come back, so idle sessions stay open.

Tracking: cameronsjo/forgectl#1496.

## What Changes

- `forgectl resume park [filter...] [--idle <duration>] [--dry-run]` stops live sessions that are provably idle, records each in a parked list, and closes its pane.
- `forgectl resume unpark [filter...|--all] [--dry-run] [--no-danger]` opens each parked session in a herdr-app tab, and takes it off the list once it is running again.
- `forgectl resume ls` marks parked sessions, and `--parked` lists only those. `--json` gains `parked_at`.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `resume`: park, unpark, and the parked mark in listings.

## Impact

- `internal/resume`: a parked list beside the snapshot store, the park run, and readers for herdr panes and hc terminals. `restart` keeps its behavior; the two share one lock.
- `internal/herdr`: `AppClient` can close the pane that shows a terminal.
- Docs: `README.md`, `docs/commands/resume.md`.
