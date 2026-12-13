## MODIFIED Requirements

### Requirement: Safe close
`surface close <name>` SHALL close the worker's workspace first, then remove its worktree only when `git status --porcelain --ignored` is empty, no skip-worktree or assume-unchanged file differs from HEAD, HEAD is on a branch, the branch has nothing beyond its upstream (or start commit) or is proven merged (Merged pull request proof), and no stash names the branch, using `git worktree remove` without `--force`. It MUST NOT delete the branch.

#### Scenario: Unpushed commits
- **WHEN** the worker branch has commits not on its upstream, and no merged pull request from it has HEAD as its head commit
- **THEN** the workspace closes, the worktree is kept with the failed check named, and the row stays at stage `closed`

#### Scenario: Git configured to hide untracked files
- **WHEN** `status.showUntrackedFiles` is `no` and the worktree holds an untracked or ignored file
- **THEN** the worktree is kept

#### Scenario: Edit to a skip-worktree or assume-unchanged file
- **WHEN** a tracked file marked skip-worktree or assume-unchanged holds content other than HEAD's, which git status does not show
- **THEN** the worktree is kept with the file named, even when a merged pull request proves the branch's commits saved

#### Scenario: Unedited flagged file
- **WHEN** every tracked file marked skip-worktree or assume-unchanged holds HEAD's content or is absent from disk, and every other check passes
- **THEN** the worktree is removed

#### Scenario: Flag listing fails
- **WHEN** listing the skip-worktree and assume-unchanged files fails
- **THEN** the worktree is kept
