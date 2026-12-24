## Why

Every machine collects small recurring chores: a scratch-folder prune, a cache sweep, a log rotation. Each is a loose script plus a hand-written LaunchAgent or crontab line. Nothing lists them, nothing says whether last night's run failed, and a new machine means rediscovering them.

Tracking: cameronsjo/forgectl#1542.

## What Changes

- **Config.** `[[schedule.job]]` declares a job: `name`, `command` (argv, no shell), exactly one of `every` and `at`, and optionally `dir`, `timeout_seconds`, `destructive`, `dry_run`, `enabled`.
- **One agent per machine.** `schedule install` loads a single LaunchAgent (a systemd user timer on Linux) that runs `schedule tick` every five minutes; `schedule uninstall` removes it. Both take no job names. `install --dry-run` prints the files.
- **Running.** `schedule tick` runs the due jobs one after another. `schedule run NAME` runs one now (`--dry-run` forces the dry run).
- **Visibility.** `schedule list [--json]` shows each job's command, schedule, mode, last run, exit code and next run. `schedule log NAME [-n N]` prints its log. `doctor` gains a `schedule` check.
- **Adoption.** `schedule import [--json]` lists user LaunchAgents and crontab entries. `schedule import ID` prints the config block to paste, what will differ, and how to switch the old entry off. It changes nothing.
- **Safety.** A `destructive` job runs its `dry_run` command instead until it says `enabled = true`.

## Capabilities

### New Capabilities

- `schedule`: declared jobs, the one agent that runs them, their state and logs, and the import path.

### Modified Capabilities

- `doctor`: a `schedule` check for a failed or overdue job, or a missing agent.

## Impact

- New verbs: `schedule list|run|tick|log|install|uninstall|import`. New config section `[schedule]`, scaffolded by `init`.
- New directory `schedule/` in forgectl's config directory: `state.json`, `logs/<name>.log`, `agent.log`.
- Docs: `docs/commands/schedule.md`, `docs/commands/doctor.md`, `docs/configuration.md`, the README roster.
