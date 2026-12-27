## 1. Remove unshipped plugin, planner, and orphaned sockstat

- [x] 1.1 Delete `cmd/forgectl-herdr/`, `internal/herdrcli/`, `internal/herdr/organize/`, and `internal/surface/sockstat/`
- [x] 1.2 Drop `organize`-exclusive helpers (`Window`, `MoveTab`, `MoveWorkspace`, `FocusWorkspace`, `FocusTab`, `Tabs`, `Panes`, `CheckApp`, `NewAppAt`, `HCBinary`, `ErrUnsupportedMove`) from `internal/herdr` while keeping `internal/herdr/ready` and active `AppClient` / 0.9 `Client` callers intact

## 2. Update specs and documentation

- [x] 2.1 Remove `herdr-workspaces` requirements and update `theme` plugin requirements to name `forgectl-docs`
- [x] 2.2 Remove `docs/commands/herdr.md` and update `README.md` and `docs/` references
- [x] 2.3 Archive `remove-forgectl-herdr` and validate OpenSpec strictly
