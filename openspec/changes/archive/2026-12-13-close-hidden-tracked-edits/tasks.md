## 1. Close

- [x] 1.1 List skip-worktree and assume-unchanged files in `InspectWorktree` and compare each to HEAD's blob; an error keeps the worktree.
- [x] 1.2 Name them in `RemovalBlockers`, which the squash-merged path's `NeedsMergeProof` also reads.
- [x] 1.3 Real-git tests: a flagged file edited (kept), unedited (removed), the listing failing (kept), and a merged pull request not lifting it.

## 2. Docs

- [x] 2.1 `docs/herdr.md`: the hidden-edit check.
