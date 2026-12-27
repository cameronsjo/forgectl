## 1. Extract heavy plugins

- [x] 1.1 Extract `forgectl desk serve` into `cmd/forgectl-desk-serve` and exec it from `internal/cli/desk_serve_unix.go`
- [x] 1.2 Extract `forgectl sessions` into standalone Rung B plugin `cmd/forgectl-sessions` and update hub pins
- [x] 1.3 Package `forgectl-desk-serve` and `forgectl-sessions` in `.goreleaser.yaml`

## 2. Remove internal/net

- [x] 2.1 Delete `internal/net` and drop the pre-`gh` reachability dial in `internal/cli/pr.go` while keeping `[net]` in `config.toml` tolerated
