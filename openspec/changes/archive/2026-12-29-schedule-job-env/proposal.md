## Why

`forgectl schedule import` previously refused every LaunchAgent plist with `EnvironmentVariables`, even when the plist only set `PATH` or `HOME` (7 of 12 periodic LaunchAgents on a typical macOS workbench, where `forgectl schedule` already supplies its own agent `PATH` and `HOME`). Supporting `PATH`/`HOME`-only `EnvironmentVariables` as an import note while adding optional `env = { KEY = "VAL" }` on `[[schedule.job]]` unlocks migrating periodic LaunchAgents into `forgectl schedule` without printing environment values during `schedule import`.

## What Changes

- Allow `[[schedule.job]]` to declare an optional `env = { KEY = "VAL" }` table merged into the job's execution environment, validating variable names and refusing control characters, invalid UTF-8, or `[redacted-arg]` markers while keeping values off `forgectl config` display surfaces.
- Update `forgectl schedule import` to accept LaunchAgents whose `EnvironmentVariables` only set `PATH` and/or `HOME` with an explanatory note, while continuing to refuse LaunchAgents with any other `EnvironmentVariables` keys without printing their values.

## Impact

- Surfaces: `[[schedule.job]]` (`env`), `forgectl schedule import`.
- Code: `internal/config/schedule.go`, `internal/schedule/{import.go,execute.go}`, `docs/commands/schedule.md`.
- Specs: `openspec/specs/schedule/spec.md`.
- Issue: CAM-3728.
