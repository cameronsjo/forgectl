## Why

`desk watch NAME --json` fails with `Unknown flag: --json`, although the verb reports a run's state (ADR-0008 rule 2). Part of cameronsjo/forgectl#1095.

## What Changes

- `desk watch NAME --json` prints one object when the watch stops, `{"outcome","rc","resume","detail"}`, the shape `desk run --json` prints. Exit codes do not change.
- `--json` with `--responses` is refused: that form prints JSON lines already.
- Without `--json` the output does not change.

## Impact

- `internal/cli/desk.go`, `internal/cli/desk_unix.go`, `docs/commands/desk.md`, `docs/json-contract.md`.
