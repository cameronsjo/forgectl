## MODIFIED Requirements

### Requirement: Unknown launch keys are named
A key under `[launch]` that forgectl does not read MUST NOT pass silently. `forgectl launch` and `forgectl launch which` (with or without `--json`) SHALL name each such key on stderr and still run, and `forgectl launch doctor` MUST report a failing `config` check naming the keys and exit non-zero.

#### Scenario: Misspelled allow_danger
- **WHEN** `[launch.defaults]` sets `allow_dangr = false` and the operator runs `forgectl launch doctor`
- **THEN** a failing check names `launch.defaults.allow_dangr`
- **AND** doctor exits non-zero

### Requirement: Declared harness binary and file trust
The binary SHALL be `bin` (absolute, or starting with `~/`), else the harness name on `PATH`. A launch MUST be refused when the config file that declares the harness is owned by someone other than the operator or root, or is writable by group or other, whether or not `bin` is set, and forgectl MUST NOT rewrite such a file.

#### Scenario: Group-writable config
- **WHEN** config.toml is group-writable and the profile's harness is a declared one with no `bin`
- **THEN** the launch is refused

## REMOVED Requirements

### Requirement: Legacy claunch.conf migration is non-destructive
**Reason**: Automatic and explicit `claunch.conf` migration and fallback are retired.
**Migration**: Declare launch profiles under `[launch]` in `config.toml`.

### Requirement: Legacy merge backs up config.toml before rewriting it
**Reason**: Automatic `claunch.conf` shadow-merging is retired.
**Migration**: None.
