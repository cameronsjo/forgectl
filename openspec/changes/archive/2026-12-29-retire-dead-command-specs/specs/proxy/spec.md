## REMOVED Requirements

### Requirement: use emits a fixed shell batch
**Reason**: The `forgectl proxy` command group (`use`, `off`, `list`, `status`) is retired; `[proxy] launch_profile` remains supported on launch paths.
**Migration**: Set `[proxy] launch_profile` in `config.toml` for launched harnesses.

### Requirement: use refuses unrepresentable or empty profiles
**Reason**: The `forgectl proxy` command group is retired.
**Migration**: None.

### Requirement: off unsets every spelling
**Reason**: The `forgectl proxy` command group is retired.
**Migration**: None.

### Requirement: list prints names only
**Reason**: The `forgectl proxy` command group is retired.
**Migration**: Inspect `[proxy.profiles]` via `forgectl config`.

### Requirement: status reports presence, never values
**Reason**: The `forgectl proxy` command group is retired.
**Migration**: Inspect injected variables via `forgectl launch which`.

### Requirement: Launch profile injection
**Reason**: Migrated to the `launch` capability specification as the `proxy` CLI command group is retired.
**Migration**: Covered by `launch` Requirement `Launch profile injection`.

### Requirement: Launch profile refusals exit 2
**Reason**: Migrated to the `launch` capability specification as the `proxy` CLI command group is retired.
**Migration**: Covered by `launch` Requirement `Launch profile refusals exit 2`.

### Requirement: Proxy values stay off display surfaces
**Reason**: Migrated to the `launch` capability specification as the `proxy` CLI command group is retired.
**Migration**: Covered by `launch` Requirement `Proxy values stay off display surfaces`.
