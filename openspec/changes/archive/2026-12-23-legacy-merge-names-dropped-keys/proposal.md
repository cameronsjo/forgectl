## Why

Merging a legacy `claunch.conf` rewrites `[launch]` in `config.toml` without the keys forgectl does not read. The unknown-key warning then said to fix the spelling in `config.toml`, where the line no longer was. The next `launch doctor` passed with the built-in value in force.

Tracking: cameronsjo/forgectl#1743.

## What Changes

- On the run that merges, the warning names each removed key and the `config.toml` backup that still holds it.
- `launch doctor` still fails on that run, as it does for any unknown key.
- A process that waited while another one merged says the lines are in the newest `config.toml.bak` file.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `launch`: the unknown-key requirement covers keys a merge removed.

## Impact

- `internal/cli/launch_migration.go` and the three launch surfaces that print the warning.
- Docs: `docs/commands/launch.md`.
