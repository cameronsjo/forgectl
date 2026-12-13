## Why

`surface close` keeps a worker's worktree when its branch has commits beyond its upstream or, with no upstream, beyond the commit it started at. After a squash merge that deletes the remote branch, every finished worker looks like that: the commits are merged, but no ref except the local branch holds them. Those worktrees stay until somebody removes them by hand.

Tracking: CAM-2946 (Linear).

## What Changes

- Close accepts one more proof that no work is lost: a merged pull request, in the repository recorded at launch, from the worktree's branch, whose head commit is the worktree's HEAD.
- Close asks GitHub only when commits that look unpushed are the one thing keeping the worktree. Uncommitted, untracked or ignored files, a detached HEAD, a stash entry and submodules still keep it, with no GitHub read.
- A `gh` failure, or a ledger row with no recorded GitHub repository, keeps the worktree as before.
- `surface close --dry-run` makes the same read, so the preview and the close agree.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `surface`: the unpushed-commits check of a safe close.

## Impact

- `internal/surface/worker/removal.go`, new `internal/surface/merge/mergedtip.go`, `internal/cli/surface_close.go`, `docs/herdr.md`.
