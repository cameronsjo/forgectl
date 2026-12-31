## 1. Remove claunch.conf migration and fallback code

- [x] 1.1 Delete `internal/cli/launch_migration*.go`, `internal/cli/launch_scan*.go`, `internal/config/legacy_boundary*.go`, and `internal/config/legacy_usage_optin*.go`
- [x] 1.2 Remove `launch migrate`, `launch init --from-claunch`, `LegacyLaunchPath`/`LoadLegacyLaunch`/`MergeLegacyIntoLaunch`, and startup legacy-boundary probing in `internal/cli/execute.go`

## 2. Update specifications and documentation

- [x] 2.1 Remove `claunch.conf` migration requirements and legacy scenarios from `launch` and `configuration` specs
- [x] 2.2 Remove `launch migrate`, `--from-claunch`, and `claunch.conf` migration prose from `README.md` and `docs/`
- [x] 2.3 Archive `retire-claunch-migration` and validate OpenSpec strictly
