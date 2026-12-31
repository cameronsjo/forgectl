## ADDED Requirements

### Requirement: Antigravity skip-permissions posture
`[launch.defaults]` and `[[launch.project]]` SHALL accept `agy_skip_permissions` (boolean, default `false`), and `forgectl launch` SHALL accept leading `--agy-skip-permissions` unless config sets `agy_skip_permissions = false` (refused on workers and handoffs). When active with `allow_danger` on a terminal, interactive `agy` postures SHALL emit `--dangerously-skip-permissions` instead of `--sandbox` while keeping `--mode`, and withhold it under `--no-danger`, non-TTY stdout, or print mode.

#### Scenario: agy_skip_permissions preserves mode for Shift+Tab cycling
- **WHEN** `permission_mode = "auto"`, `allow_danger = true`, and `agy_skip_permissions = true` (or `--agy-skip-permissions` is passed with no explicit `agy_skip_permissions = false` in config) on a terminal
- **THEN** the argv carries `--dangerously-skip-permissions --mode auto` and omits `--sandbox`

#### Scenario: Explicit agy_skip_permissions false in config wins over CLI flag
- **WHEN** a profile sets `agy_skip_permissions = false` and the operator runs `forgectl launch --harness agy --agy-skip-permissions` on a terminal
- **THEN** the argv carries `--sandbox` instead of `--dangerously-skip-permissions`

#### Scenario: agy_skip_permissions withheld under no-danger, non-TTY, and print mode
- **WHEN** `agy_skip_permissions = true` (or `--agy-skip-permissions` is passed) and the launch runs with `--no-danger`, `FORGECTL_LAUNCH_NO_DANGER=1`, `allow_danger = false`, non-terminal stdout, or `-p`
- **THEN** the argv carries `--sandbox` and omits `--dangerously-skip-permissions`
