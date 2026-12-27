## Why

`internal/desk/deskweb` (the sole main-binary importer of `goldmark`, `bluemonday`, `gorilla/css`, `douceur`, `golang.org/x/net/html`, and embedded Artificer fonts) and `internal/sessions` (the sole importer of `github.com/jackc/pgx/v5`) sit in the main `forgectl` binary's dependency graph, costing ~1.75 MB of pre-`main()` `init()` heap and >10,500 `init()` allocations on every CLI invocation (`--version` and hook verbs included). Meanwhile `internal/net` only exists to dial `1.1.1.1:443` with a 1 s timeout inside `forgectl pr <ref>` right before `gh` runs (Linear CAM-3712).

## What Changes

- Extract `forgectl desk serve` into a standalone companion binary `cmd/forgectl-desk-serve` (shipped in GoReleaser archives and the Homebrew cask) that `forgectl desk serve` execs as a sibling or on `PATH`, dropping `internal/desk/deskweb`, `goldmark`, `bluemonday`, and `internal/artificerassets` from `.`.
- Extract `forgectl sessions` into a standalone Rung B plugin binary `cmd/forgectl-sessions` (shipped in GoReleaser archives and the Homebrew cask), removing `sessionsModule` from `allModules()` and `hubPinned` while keeping `[sessions]` config handling intact and dropping `github.com/jackc/pgx/v5` from `.`.
- Delete `internal/net` and the pre-`gh` TCP probe in `forgectl pr <ref>`, keeping `[net]` in `config.toml` harmless and ignored.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `hub-menu`: `sessions` moves to the standalone `forgectl-sessions` Rung B plugin binary, leaving `pr` and `projects` as the hub's pinned commands.

## Impact

- `cmd/forgectl-desk-serve`, `internal/deskservecli`, `internal/cli/desk_serve_unix.go`, `cmd/forgectl-sessions`, `internal/sessionscli`, `internal/cli/{modules,hub,pr}.go`, `internal/net` (deleted), `internal/config/config.go`, `.goreleaser.yaml`.
