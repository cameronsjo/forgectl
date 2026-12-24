## 1. Launch a worker that can only read

- [x] 1.1 Build a read-only claude invocation, and refuse one for codex, pi or a non-worker
- [x] 1.2 Add `surface launch --read-only`, and refuse to start a worker with no worktree from any other build
- [x] 1.3 Record `read_only` in the ledger row, and skip the worktree in `list`, `close` and `forget`
- [x] 1.4 Give the launch brief its own rules
- [x] 1.5 Help text and `docs/commands/launch.md`
- [x] 1.7 Record the session id outside the ledger row, refuse it in `resume`, and skip it in `resume restart`
- [ ] 1.6 Archive this change, and mention the mode in `docs/herdr.md`, once the open pull request that edits `openspec/specs/surface/spec.md` and `docs/herdr.md` (#1788) is merged
