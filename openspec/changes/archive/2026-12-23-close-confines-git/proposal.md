## Why

`surface close` runs `git worktree remove`, whose own dirty check is a child `git status --ignore-submodules=none`. forgectl lists and blanks the filter drivers of every repository it can see first. A process that outlives the workspace can still populate a submodule, or swap the worktree's `.git`, after that listing and git's validation, and the child then runs that repository's filter as the operator.

Tracking: cameronsjo/forgectl#1340.

## What Changes

- The remove carries git config under which git dies in any repository whose git dir is not the main one's or the worktree's own. The config is written to forgectl's private state directory, not TMPDIR, which a sandboxed worker can often write. A repository swapped in is refused before git reads its index, so the remove fails and the worktree is kept.
- The worktree's `.git` is checked again just before the remove, as the inspection checks it.
- `git worktree remove` still runs without `--force`, and git's own dirty check still runs.

- Not covered: a process that can write inside the main repository's `.git`, which holds the worktree's git dir and the config git reads.

## Capabilities

### Modified Capabilities

- `surface`: Safe close never runs git in a repository that appeared after its checks.

## Impact

- `internal/surface/worker/removal.go`, `internal/surface/worker/removal_confine.go`, their tests, `docs/herdr.md`.
