## ADDED Requirements

### Requirement: Match symlinks resolve outside repositories only
A `[[launch.project]]` `match` written through a symlink SHALL resolve to its target when the symlink lies outside every git worktree. A `match` that goes through a symlink whose parent directory lies inside a git worktree MUST NOT apply, and forgectl SHALL warn naming that symlink. A `match` that cannot be resolved SHALL be compared as written, with a warning. The working directory SHALL be compared physically.

#### Scenario: Symlink above a repository
- **WHEN** `~/src` is a symlink to `/Volumes/x/src`, outside any git worktree, and a block matches `~/src/foo`
- **THEN** the block applies in `/Volumes/x/src/foo` and below

#### Scenario: Symlink committed inside a repository
- **WHEN** the repository `~/src/foo` commits `scratch -> ..` and a block with `allow_danger` matches `~/src/foo/scratch`
- **THEN** the block does not apply anywhere in `~/src/foo`
- **AND** a warning names `~/src/foo/scratch` as a symlink inside a git worktree
