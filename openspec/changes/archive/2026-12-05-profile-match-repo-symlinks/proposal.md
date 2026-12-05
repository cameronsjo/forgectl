## Why

#1531 made a `[[launch.project]]` `match` follow symlinks so a block written through a moved `~/src` still applies (cameronsjo/forgectl#1042). It followed every symlink, including one a repository can commit: a committed `scratch -> ..` widened a block written for `<repo>/scratch` (say with `allow_danger`) to the whole repo. #1262 had backed out the same idea for that reason. Cameron chose (2026-12-05) to refuse symlinks inside a repo.

Tracking: cameronsjo/forgectl#1042, Linear CAM-2427.

## What Changes

- A `match` path is resolved one component at a time. A symlink whose parent directory lies inside a git worktree (a `.git` directory or file at or above it) is not followed: the block does not apply, and a warning names the symlink and the worktree.
- A symlink outside every worktree, such as `~/src -> /Volumes/x/src`, is still followed.
- The cwd stays resolved physically, unchanged: the posture is chosen for the directory the session really runs in, so a repo symlink cannot make a block cover more through the cwd.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `launch`: a new requirement states how `match` symlinks resolve.

## Impact

- `internal/launch/profile.go` (`physicalMatch`, new `resolveMatchPath`, `enclosingWorktree`), tests in `internal/launch/profile_symlink_test.go`.
- A block written through a symlink inside a repository, which matched since #1531, stops matching and warns.
