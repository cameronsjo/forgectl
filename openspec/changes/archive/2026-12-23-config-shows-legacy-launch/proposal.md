## Why

With no `[launch]` section and an unmigrated `claunch.conf`, `launch`, `launch which` and `resume` run with the legacy profile, but `forgectl config` showed the built-in defaults.

Tracking: cameronsjo/forgectl#1702.

## What Changes

- The `[launch] resolved` block and `launch_resolved` show the profile launch would use, read from `claunch.conf` when `config.toml` has no `[launch]` section, and with the pending merge applied when it has one.
- `launch_resolved` gains `config_path` and `config_note`, the pair `launch which --json` already reports. The text output names the legacy file.
- `forgectl config` still writes nothing: it reads the legacy file and does not migrate it.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `configuration`: a new requirement states which profile `config` shows as resolved.

## Impact

- `internal/cli/config_cmd.go`, `internal/config/describe.go`.
- Docs: `docs/configuration.md`.
