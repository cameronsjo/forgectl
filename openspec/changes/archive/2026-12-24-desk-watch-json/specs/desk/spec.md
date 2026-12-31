## ADDED Requirements

### Requirement: Watch verdict as JSON
`forgectl desk watch <name> --json` SHALL print no event lines and, when the watch stops, one object `{"outcome","rc","resume","detail"}` on stdout in the shape of `desk run --json`, with `outcome` one of `finished`, `lost`, `skipped`, `not_found` or `running`. Exit codes MUST be the same as without `--json`. `resume` MUST be empty unless `outcome` is `running`. On 130 and 141 it SHALL write one failure object carrying `resume` to stderr. `--json` with `--responses` MUST exit 2.

#### Scenario: Watched run fails
- **WHEN** an agent runs `forgectl desk watch 17-fix --json` and the run ends with rc 3
- **THEN** stdout is one object with `outcome` `finished` and `rc` 3, stderr is empty, and the exit code is 1

#### Scenario: Deadline passes with --json
- **WHEN** `forgectl desk watch 17-fix --json --deadline 60` runs and nobody approves the item within 60 seconds
- **THEN** it exits 75 with `outcome` `running` and a `resume` command that keeps `--json`
