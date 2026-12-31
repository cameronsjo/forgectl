## Why

`claunch` was retired months ago, yet `forgectl` still carries over two thousand lines of automatic and explicit `claunch.conf` migration, boundary probing on startup, and merge backup machinery (`launch migrate`, `launch init --from-claunch`, `FORGECTL_SKIP_LEGACY_MIGRATE`, and `LegacyMigrationBoundary`). Retiring the migration subsystem removes dead startup I/O and leaves `config.toml`'s `[launch]` section as the single source of launch posture.

## What Changes

- **BREAKING** Remove `forgectl launch migrate`, `forgectl launch init --from-claunch`, `FORGECTL_SKIP_LEGACY_MIGRATE`, and all automatic `claunch.conf` fallback and shadow-merge logic.
- Update the `launch` and `configuration` specifications to describe `config.toml` as the sole launch configuration source.

## Impact

- Surfaces: `forgectl launch migrate` (removed), `forgectl launch init --from-claunch` (removed).
- Code: `internal/cli/{launch_migration*,launch_scan*,launch,launch_which,launch_doctor,launch_init,config_cmd,config_writer*,execute,init_cmd}.go`, `internal/config/{legacy_boundary*,legacy_usage_optin*,config,launch_harness}.go`, `internal/launch/claudepath.go`.
- Docs & specs: `openspec/specs/{launch,configuration}/spec.md`, `docs/commands/{launch,schedule}.md`, `docs/configuration.md`, `README.md`.
- Issue: CAM-3728.
