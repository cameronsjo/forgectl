## 1. Built-in `agy` harness

- [x] 1.1 Add `agy_binary_path` (`FORGECTL_AGY_BIN`), file-trust tracking, and legacy-migration exclusion in `internal/config` and `internal/cli/launch_migration.go`.
- [x] 1.2 Promote `agy` in `isBuiltinHarness`, add `internal/launch/agycli.go` posture/print/passthrough builders, validate `agy` modes and models, and wire `ResolveBinary`/`AgyPath`/`selectPosture`/`EmitBanner`.
- [x] 1.3 Refuse `agy` for coordinator workers and handoffs before worktree or ledger creation.
- [x] 1.4 Admit `agy` binary sources in `internal/surface/policy.go` and `agent.kind=agy` in `internal/surface/hcadapter/labels.go`.

## 2. `--harness` and `--yolo` flags

- [x] 2.1 Add leading `--harness <name>` and `--yolo` to `forgectl launch`, `--harness <name>` to `forgectl launch which`, and `--yolo` to interactive `forgectl surface launch`.
- [x] 2.2 Implement fail-closed `applyYolo` refusing `--no-danger`, `FORGECTL_LAUNCH_NO_DANGER`, `allow_danger = false`, workers, and handoffs.

## 3. Tests and docs

- [x] 3.1 Update custom-harness tests and examples that used `agy` as a placeholder name, and add unit and CLI coverage for built-in `agy` and `--yolo`.
- [x] 3.2 Update `docs/commands/launch.md` and `launch init` scaffold comments.
