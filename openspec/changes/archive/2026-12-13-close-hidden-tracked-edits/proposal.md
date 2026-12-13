## Why

`surface close` judges a worktree's unsaved work by `git status`. git status does not look at tracked files marked skip-worktree or assume-unchanged, and `git worktree remove` checks the same way, so close could remove a worktree holding edits to such a file and lose them.

Tracking: CAM-2965.

## What Changes

- Close lists the tracked files marked skip-worktree or assume-unchanged (`git ls-files -v`) and keeps the worktree, naming them, when any holds content other than HEAD's. The content is hashed without filters, so a file that only a filter would make equal also keeps it. A flagged path with nothing on disk, as sparse checkout leaves it, keeps nothing.
- A failure in that listing, or in reading a flagged file, keeps the worktree.
- The check is a removal blocker, so it holds on every path that removes a worktree: a plain close, `--dry-run`, the drain's closers, and the squash-merged path, where a merged pull request lifts only the unpushed-commits blocker.

## Capabilities

### Modified Capabilities

- `surface`: Safe close also refuses hidden edits to skip-worktree and assume-unchanged files.

## Impact

- `internal/surface/worker/removal.go`, its tests, `docs/herdr.md`.
