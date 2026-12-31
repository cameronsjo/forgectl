## Why

A `[[launch.project]]` block refused for a symlink inside a repository was reported only as a log warning. `launch which --json` showed the fallback posture and nothing else, so a script could not tell that a block had been meant to apply.

Tracking: cameronsjo/forgectl#1571 (item 5; items 2 and 6 are documented).

## What Changes

- `launch which` prints a `refused` row for each block that would have applied in the current directory but was refused for a symlink inside a git worktree.
- `launch which --json` lists them as `refused_matches`. The key is absent when there are none.
- The docs say that only git worktrees are detected. The code says that the symlink walk is written for Unix.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `launch`: a new requirement on what `launch which` reports.

## Impact

- `internal/launch/profile.go`, `internal/cli/launch_which.go`.
- Docs: `docs/commands/launch.md`.
