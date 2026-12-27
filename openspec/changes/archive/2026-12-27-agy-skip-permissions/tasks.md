## 1. Config and Launch Profile

- [x] 1.1 Add `agy_skip_permissions` (`*bool`) to `LaunchDefaults` and `LaunchProject`, `isZero()`, and `MergeLegacyIntoLaunch` in `internal/config/config.go`.
- [x] 1.2 Resolve `AgySkipPermissions` and `AgySkipPermissionsSet` in `internal/launch/profile.go`.
- [x] 1.3 Emit `--dangerously-skip-permissions` alongside `--mode` in `AgySessionArgs` when `AgySkipPermissions && AllowDanger` on a terminal, and withhold it under `--no-danger`, `FORGECTL_LAUNCH_NO_DANGER`, `allow_danger = false`, non-terminal stdout, and print mode.

## 2. CLI and Surface Wiring

- [x] 2.1 Add leading `--agy-skip-permissions` to `forgectl launch` and `--agy-skip-permissions` to interactive `forgectl surface launch`, refusing workers and handoffs.
- [x] 2.2 Surface `agy_skip_permissions` in `forgectl launch which`, `forgectl config`, `launch init` scaffold comments, and `docs/commands/launch.md`.

## 3. Verification

- [x] 3.1 Add unit and CLI tests covering `agy_skip_permissions`, `--agy-skip-permissions`, `--mode` preservation (`plan`, `acceptEdits`, `auto`), explicit `agy_skip_permissions = false` precedence, `--no-danger`, `FORGECTL_LAUNCH_NO_DANGER`, `allow_danger = false`, non-TTY stdout, print mode, and surface worker/handoff refusals.
