## Why

`cmd/forgectl-herdr` (`forgectl herdr organize`) was never added to `.goreleaser.yaml` and never shipped in releases, is shadowed on `PATH` where an older `forgectl-herdr` script remains, and cannot move tabs across spaces in herdr-app (`ErrUnsupportedMove`). Meanwhile `internal/surface/sockstat` has zero callers left after the Rex, cmux, and tmux prunes. Removing them drops 5,939 lines of unshipped or orphaned code while keeping `internal/herdr/ready`, the active `herdr-app` client (`app.go`, `host.go`), and the herdr 0.9 client helpers still used by `attention` and `desk`.

## What Changes

- **BREAKING** Remove `cmd/forgectl-herdr`, `internal/herdrcli`, and `internal/herdr/organize`, along with the `organize`-exclusive helpers on `internal/herdr.AppClient` and `internal/herdr.Window`. An existing `[herdr.organize]` table in `config.toml` continues to load and does nothing.
- Remove the orphaned `internal/surface/sockstat` package.
- Retire the `herdr-workspaces` capability specification and update `theme` and `docs/` so only `forgectl-docs` is named as a shipped plugin binary.

## Impact

- Surfaces: `cmd/forgectl-herdr` (removed), `docs/commands/herdr.md` (removed).
- Code: `cmd/forgectl-herdr/`, `internal/herdrcli/`, `internal/herdr/organize/`, `internal/herdr/{app.go,app_test.go,doc.go,window.go}`, `internal/surface/sockstat/`, `internal/fangsafe/`.
- Docs & specs: `openspec/specs/herdr-workspaces/spec.md`, `openspec/specs/theme/spec.md`, `docs/{configuration,herdr,hosts,json-contract}.md`, `docs/adr/0015-exit-code-table-appendix.md`, `README.md`.
- Issue: CAM-3711.
