## ADDED Requirements

### Requirement: Resolved launch block shows the profile launch would use
The resolved `[launch]` block of `forgectl config` (`launch_resolved` under `--json`) SHALL show the defaults profile from the source `forgectl launch` reads: `config.toml`'s `[launch]` section with any pending `claunch.conf` merge applied, else a legacy `claunch.conf`, else built-in defaults. `launch_resolved` SHALL carry that source as `config_path` and `config_note`. `forgectl config` MUST NOT migrate or change either file.

#### Scenario: Legacy profile in effect
- **WHEN** `config.toml` has no `[launch]` section, `claunch.conf` sets `model = "sonnet"` under `[defaults]`, and the operator runs `forgectl config --json`
- **THEN** `launch_resolved.model` is `sonnet`, `config_note` is `legacy` and `config_path` names `claunch.conf`
- **AND** both files are unchanged

#### Scenario: Empty launch table
- **WHEN** `config.toml` holds an empty `[launch]` table beside a `claunch.conf` and `FORGECTL_SKIP_LEGACY_MIGRATE=1` is set
- **THEN** `launch_resolved` shows the built-in defaults with an empty `config_note`

#### Scenario: Merge pending
- **WHEN** `config.toml` has a `[launch]` section with no `permission_mode` and an unmigrated `claunch.conf` sets one
- **THEN** `launch_resolved` shows the value from `claunch.conf` and `config_note` says a merge is pending
- **AND** both files are unchanged

#### Scenario: Config that does not parse
- **WHEN** `config.toml` does not parse and a `claunch.conf` exists
- **THEN** `launch_resolved` does not present the legacy profile
