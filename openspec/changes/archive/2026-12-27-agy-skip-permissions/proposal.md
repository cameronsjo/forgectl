## Why

Antigravity CLI (`agy`) separates its execution mode (`--mode` / `Shift+Tab`, cycling `default`, `accept-edits`, `auto`, and `plan`) from its tool-permission bypass flag (`--dangerously-skip-permissions`). Unlike Claude Code's `--allow-dangerously-skip-permissions`, `agy` has no mid-session flag to toggle into `--dangerously-skip-permissions` once started with `--sandbox`, while `--yolo` / `permission_mode = "bypassPermissions"` drops `--mode` and refuses `--no-danger` instead of turning bypass off. Operators who keep `[launch.defaults] permission_mode = "auto"` for Claude Code need a per-harness `agy` setting (and CLI flag for shell wrappers) that keeps `--dangerously-skip-permissions` always on for interactive terminal `agy` sessions while preserving `--mode` for startup posture and `Shift+Tab` mode cycling.

## What Changes

- Add `agy_skip_permissions` (`*bool`, default `false`) to `[launch.defaults]` and `[[launch.project]]` (including legacy-merge support and display in `forgectl launch which` and `forgectl config`).
- Add leading `--agy-skip-permissions` on `forgectl launch` and `--agy-skip-permissions` on interactive `forgectl surface launch`, enabling `AgySkipPermissions` when `config.toml` did not explicitly set `agy_skip_permissions = false` and refusing worker and handoff launches.
- Update `AgySessionArgs` and `selectPosture` so interactive terminal `agy` launches with `AgySkipPermissions && AllowDanger` replace `--sandbox` with `--dangerously-skip-permissions` while preserving `--mode` (`plan`, `accept-edits`, `auto`), and withhold `--dangerously-skip-permissions` under `allow_danger = false`, `--no-danger`, `FORGECTL_LAUNCH_NO_DANGER`, non-terminal stdout, and `-p`/`--print`/`--prompt` print mode.

## Capabilities

### Modified Capabilities

- `launch`: `agy_skip_permissions` profile key and leading `--agy-skip-permissions` flag preserving `--mode` on interactive terminal `agy` launches.
- `surface`: `--agy-skip-permissions` on interactive `forgectl surface launch` with worker and handoff refusals.

## Impact

- `internal/config`, `internal/launch`, `internal/cli`, `docs/commands/launch.md`.
