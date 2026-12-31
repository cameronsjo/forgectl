## MODIFIED Requirements

### Requirement: Flag refusals before any source runs
`status` MUST refuse, before any section runs and with exit 2 (code `usage_error` under `--json`), a `--timeout` of zero or less, a negative `--limit`, `--limit` with `--tui`, and `--tui` with `--json` or `--strict`.

#### Scenario: Zero timeout
- **WHEN** `forgectl status --timeout 0s` is run
- **THEN** it exits 2 and no section source runs

#### Scenario: Negative limit under --json
- **WHEN** `forgectl status --json --limit -1` is run
- **THEN** stdout is empty, stderr holds one object with code `usage_error`, and the exit status is 2
