## 1. Match resolution

- [x] 1.1 Tests first: a symlink above a repo still matches; a committed in-repo `scratch -> ..` does not widen (clone, linked worktree, repo under a moved src); the warning names the symlink; a repo link cannot choose the block through the cwd; the walk applies `..` after the link before it; a link loop warns and matches lexically.
- [x] 1.2 `resolveMatchPath` walks the match component by component and refuses a symlink inside a git worktree; `physicalMatch` warns and skips that block.
- [x] 1.3 Archive this change in the PR that finishes it.
