## ADDED Requirements

### Requirement: Resolved launch block shows the profile launch would use
The resolved `[launch]` block of `forgectl config` (`launch_resolved` under `--json`) SHALL show the defaults profile from the source `forgectl launch` reads: `config.toml`'s `[launch]` section, else a legacy `claunch.conf`, else built-in defaults. `launch_resolved` SHALL carry that source as `config_path` and `config_note`. `forgectl config` MUST NOT migrate or change either file.

#### Scenario: Legacy profile in effect
- **WHEN** `config.toml` has no `[launch]` section, `claunch.conf` sets `model = "sonnet"` under `[defaults]`, and the operator runs `forgectl config --json`
- **THEN** `launch_resolved.model` is `sonnet`, `config_note` is `legacy` and `config_path` names `claunch.conf`
- **AND** both files are unchanged

#### Scenario: Empty launch table
- **WHEN** `config.toml` holds an empty `[launch]` table beside a `claunch.conf`
- **THEN** `launch_resolved` shows the built-in defaults with an empty `config_note`

#### Scenario: Config that does not parse
- **WHEN** `config.toml` does not parse and a `claunch.conf` exists
- **THEN** `launch_resolved` does not present the legacy profile
