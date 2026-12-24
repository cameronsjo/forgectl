## Why

`desk status --json` calls an item's state `state` and its kind `script` or `batch`. `desk runs --json` and `desk show --json` call the state `live`, with other words (`ended` for `done`), and use `kind` for the run's source. A caller has to translate between verbs.

Tracking: cameronsjo/forgectl#1095.

## What Changes

- `desk runs --json` and `desk show --json` add `state` and `item_kind`, with the values `desk status` uses. `live` and `kind` are unchanged (ADR-0008: additive only).

## Capabilities

### Modified Capabilities

- `desk`: runs and show name an item's state and kind as status does.

## Impact

- `internal/cli/desk_runs.go`, `internal/cli/desk_runs_unix.go`, `internal/runview`, `docs/commands/desk.md`.
