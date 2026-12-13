## 1. Merged pull request proof

- [x] 1.1 Test, with real git and a stub `gh`: a merged PR at the tip removes the worktree; a merged PR at another tip, an open or closed-unmerged PR, and a `gh` error keep it, in the close and in its preview.
- [x] 1.2 Read the merged PRs of a branch in the recorded repository and match the head commit to the tip.
- [x] 1.3 Lift only the unpushed-commits check on a match, and ask GitHub only when that check stands alone.
- [x] 1.4 Document it in `docs/herdr.md` and the command's help.
