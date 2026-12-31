## Why

`desk status NAME` prints `state=done` for a failed run, which the dashboard calls failed. For a waiting item it prints an `events=` path under `done/` without saying that the file does not exist yet. `--json` already carries both facts (`work`, `events_exists`); the text form did not. Part of cameronsjo/forgectl#1095.

## What Changes

- The text detail prints `work_status`, `work_on` and `work_reason`, the same values as `--json`'s `work`.
- An `events=` line for a file that is not there yet is followed by `events_exists=false`.
- `state` keeps its values, and `--json` does not change.

## Impact

- `internal/cli/desk_unix.go`, `desk status --help`, `docs/commands/desk.md`.
