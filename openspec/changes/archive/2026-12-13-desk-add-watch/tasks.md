## 1. Flags

- [x] 1.1 `desk add --watch`: print `watch=forgectl desk watch <name> --deadline 0` last (and `--dir` when given), add `watch` to `--json`, refuse an unquotable `--dir` before queuing.
- [x] 1.2 `desk ask --watch`: the `watch=` line carries `--deadline 0`; `--json` adds `watch`; the remote words carry `--watch`.
- [x] 1.3 Tests: the printed command, run with no terminal and a one-second default deadline, waits past it and exits 0 (rc 0), 1 (rc 3), 1 (skipped), and 0 once the ask is answered.
- [x] 1.4 A `--deadline 0` watch keeps `--deadline 0` in its `resume=` line (run and `--responses`), so a resumed watch with no terminal does not fall back to 540 seconds.

## 2. Docs

- [x] 2.1 `desk add`, `desk ask` and `desk watch` help: `--watch`, and `--deadline 0` as no deadline.
- [x] 2.2 `docs/commands/desk.md`: the agent protocol and the flag tables.
