## ADDED Requirements

### Requirement: Close keeps git to the worktree's repositories
The `git worktree remove` that `surface close` runs MUST NOT let git run in a repository whose git dir is neither the main repository's nor the worktree's own, submodules included. When git would, the remove SHALL fail and the worktree is kept. The config that enforces this MUST NOT be written to the temporary directory. A process that can write inside the main repository's `.git` is not covered.

#### Scenario: Submodule populated during the remove
- **WHEN** a process puts a repository at a gitlink's path after git has checked the worktree for submodules
- **THEN** no filter driver of that repository runs, and the worktree is kept with the reason named

#### Scenario: Worktree's .git replaced during the remove
- **WHEN** a process points the worktree's `.git` at another repository after git has validated it
- **THEN** no filter driver of that repository runs, and the worktree is kept with the reason named
