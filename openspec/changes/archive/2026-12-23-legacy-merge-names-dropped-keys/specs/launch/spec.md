## MODIFIED Requirements

### Requirement: Unknown launch keys are named
A key under `[launch]` that forgectl does not read MUST NOT pass silently. `forgectl launch` and `forgectl launch which` (with or without `--json`) SHALL name each such key on stderr and still run, and `forgectl launch doctor` MUST report a failing `config` check naming the keys and exit non-zero. When a legacy merge on the same run removed the keys from `config.toml`, the message MUST name the backup file that still holds them instead of pointing at `config.toml`.

#### Scenario: Misspelled allow_danger
- **WHEN** `[launch.defaults]` sets `allow_dangr = false` and the operator runs `forgectl launch doctor`
- **THEN** a failing check names `launch.defaults.allow_dangr`
- **AND** doctor exits non-zero

#### Scenario: Merge removes a misspelled key
- **WHEN** `[launch.defaults]` sets `allow_dangr = false`, `claunch.conf` adds a key `config.toml` lacks, and the operator runs `forgectl launch which`
- **THEN** stderr names `launch.defaults.allow_dangr` and the `config.toml.bak` file that still holds the line
