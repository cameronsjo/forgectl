## Why

Every capped launch creates a branch and a worktree. A watcher that needs a model, such as one that reads new comments on an issue and decides whether they need attention, commits nothing, so it has no use for either. The only way to start one was outside forgectl, without the worker posture cap, the folder-trust check or a ledger row (cameronsjo/forgectl#1438).

## What Changes

- `surface launch --read-only` starts a claude worker in the repository root with no worktree and no branch.
- The worker's only tools are `Read`, `Grep` and `Glob`, no MCP tool is available, and its permission mode is at most `default`.
- A build that is not read-only is refused before anything starts. codex and pi are refused.
- The worker has a ledger row (`read_only`), and the worker verbs act on it without looking for a worktree under its name.
- `forgectl resume` refuses the worker's session, open or closed, and `resume restart` leaves it running.

## Impact

- `internal/launch`, `internal/surface/worker`, `internal/resume`, `internal/cli/surface*.go`, `internal/cli/resume*.go`, `docs/commands/launch.md`, `docs/commands/resume.md`.
- A forgectl from before this change refuses a ledger that holds a `read_only` row, as it does for any newer field.
