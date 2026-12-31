## MODIFIED Requirements

### Requirement: Worker posture and environment
A worker MUST inherit only an allowlisted environment (such as `PATH`, `HOME`, `TERM`, locale, `CLAUDE_CONFIG_DIR`, `SSH_AUTH_SOCK`, and herdr pane ids). Its permission mode SHALL come from `[launch.worker]`, `auto` by default; `dontAsk`, `bypassPermissions`, and dangerous-skip flags MUST be refused. `--model` MUST be a plain token of at most 64 characters not starting with `-`; an unknown `--profile` is refused.

#### Scenario: Launcher secrets withheld
- **WHEN** the launching shell exports an unrelated API token variable
- **THEN** the worker's environment does not contain it

### Requirement: Worker follows the launcher's mode
`surface launch --worktree --inherit-mode <mode>` SHALL take the launching session's Claude Code permission mode as a ceiling: no claude worker MUST be looser than it, whatever `[launch.worker]` or the matched project block sets. Without `[launch.worker] inherit_launcher_mode = true` it MUST NOT raise a worker; with it, a worker SHALL take the launcher's mode capped at `auto`. `inherit_launcher_mode` with `permission_mode`, an unknown mode, or the flag without `--worktree` MUST be refused.

#### Scenario: Auto coordinator
- **WHEN** a coordinator in auto launches a worker with `--inherit-mode auto` and `[launch.worker] permission_mode = "auto"`
- **THEN** the worker starts in auto

#### Scenario: A claim does not raise
- **WHEN** the launch passes `--inherit-mode auto` and `[launch.worker] permission_mode = "acceptEdits"`
- **THEN** the worker starts in `acceptEdits`

#### Scenario: Plan launcher caps an explicit worker mode
- **WHEN** `[launch.worker] permission_mode = "auto"` and the launch passes `--inherit-mode plan`
- **THEN** the worker starts in plan

#### Scenario: Operator opt-in
- **WHEN** `[launch.worker] inherit_launcher_mode = true` and the launch passes `--inherit-mode auto`
- **THEN** the worker starts in auto

#### Scenario: Bypass launcher
- **WHEN** the launch passes `--inherit-mode bypassPermissions` and `[launch.worker] permission_mode = "auto"`
- **THEN** the worker starts in auto, never looser
