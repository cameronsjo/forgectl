## REMOVED Requirements

### Requirement: Component locations from config or environment
**Reason**: The `forgectl bench` CLI command group is retired; `internal/bench` health probing remains used internally by `status` and `doctor`.
**Migration**: Run `forgectl status` or `forgectl doctor`.

### Requirement: Health card always exits 0
**Reason**: The `forgectl bench` CLI command group is retired.
**Migration**: Run `forgectl status` or `forgectl doctor`.

### Requirement: Machine-readable status
**Reason**: The `forgectl bench` CLI command group is retired.
**Migration**: Run `forgectl status --json` or `forgectl doctor --json`.

### Requirement: Bring-up through each system's own entrypoint
**Reason**: `forgectl bench up` and `internal/bench/lifecycle.go` are retired.
**Migration**: Start `hearth` and `chronicle` via their own entrypoints directly.

### Requirement: Open a bench UI
**Reason**: `forgectl bench open` and `internal/bench/lifecycle.go` are retired.
**Migration**: Open the bench URL directly in a browser.

### Requirement: Opt-in session telemetry
**Reason**: Migrated to the `launch` capability specification as the `bench` CLI command group is retired.
**Migration**: Covered by `launch` Requirement `Opt-in session telemetry`.

### Requirement: Launch profile overrides injected telemetry
**Reason**: Migrated to the `launch` capability specification as the `bench` CLI command group is retired.
**Migration**: Covered by `launch` Requirement `Launch profile overrides injected telemetry`.
