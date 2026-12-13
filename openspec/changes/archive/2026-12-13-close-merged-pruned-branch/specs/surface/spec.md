## ADDED Requirements

### Requirement: Merged pull request proof
`surface close` SHALL count the commits of a branch with no upstream as saved when a merged pull request from that branch, in the repository recorded at launch and not a fork, has the worktree's HEAD as its head commit. It SHALL read GitHub only when those commits are the one failed check, in `--dry-run` too. A failed read, or a row with no recorded repository, MUST keep the worktree.

#### Scenario: Squash-merged and the remote branch deleted
- **WHEN** the worktree is clean, its branch has no upstream, and a merged pull request from that branch has HEAD as its head commit
- **THEN** the worktree and the ledger row are removed and the local branch stays

#### Scenario: Commits after the merge
- **WHEN** the branch's pull request merged at an earlier commit than HEAD
- **THEN** the worktree is kept with the unpushed commits named

#### Scenario: A fork's pull request
- **WHEN** the only merged pull request at HEAD comes from a fork's branch of the same name
- **THEN** the worktree is kept with the unpushed commits named

#### Scenario: GitHub cannot be read
- **WHEN** the pull request read fails
- **THEN** the worktree is kept with the unpushed commits named

## MODIFIED Requirements

### Requirement: Safe close
`surface close <name>` SHALL close the worker's workspace first, then remove its worktree only when `git status --porcelain --ignored` is empty, HEAD is on a branch, the branch has nothing beyond its upstream (or start commit) or is proven merged (Merged pull request proof), and no stash names the branch, using `git worktree remove` without `--force`. It MUST NOT delete the branch.

#### Scenario: Unpushed commits
- **WHEN** the worker branch has commits not on its upstream, and no merged pull request from it has HEAD as its head commit
- **THEN** the workspace closes, the worktree is kept with the failed check named, and the row stays at stage `closed`

#### Scenario: Git configured to hide untracked files
- **WHEN** `status.showUntrackedFiles` is `no` and the worktree holds an untracked or ignored file
- **THEN** the worktree is kept
