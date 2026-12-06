## 1. Withdraw

- [x] 1.1 `StateWithdrawn`, `State.Terminal()`, and `KindWithdrawn` outside `Kinds`; every "no longer open" check uses `Terminal()`
- [x] 1.2 Asker token stored by `desk ask` from the environment; `desk withdraw` checks it, `--from-other` recorded
- [x] 1.3 Token sent to and checked on the remote asks host; reason quoted as one word
- [x] 1.4 `desk watch --responses` exits 79 on a withdrawn ask; quotas ignore withdrawn asks
- [x] 1.5 Withdrawals shown in `desk asks --all`, `desk ui` and `desk serve`; no notify

## 2. Docs

- [x] 2.1 `docs/commands/desk.md` and the bundled skill's desk reference
