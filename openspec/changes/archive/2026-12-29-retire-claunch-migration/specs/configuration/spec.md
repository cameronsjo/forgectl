## MODIFIED Requirements

### Requirement: Resolved launch block shows the profile launch would use
The resolved `[launch]` block of `forgectl config` (`launch_resolved` under `--json`) SHALL show the defaults profile from `config.toml`'s `[launch]` section, or built-in defaults when absent or when `config.toml` does not parse. `launch_resolved` SHALL carry that source as `config_path` and `config_note`.

#### Scenario: Configured launch defaults
- **WHEN** `config.toml` sets `model = "sonnet"` under `[launch.defaults]` and the operator runs `forgectl config --json`
- **THEN** `launch_resolved.model` is `sonnet` and `config_path` names `config.toml`

#### Scenario: Config that does not parse
- **WHEN** `config.toml` does not parse and the operator runs `forgectl config --json`
- **THEN** `launch_resolved` shows the built-in defaults
