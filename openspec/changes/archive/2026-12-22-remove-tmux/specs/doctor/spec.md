## MODIFIED Requirements

### Requirement: Exit status reflects failures only
`doctor` SHALL exit 0 when no check is `fail` (`warn` and `skip` exit 0) and exit 1 when at least one check is `fail`. Without `--json`, a failing run MUST end with a line naming the failed checks.

#### Scenario: One failed check
- **WHEN** only the `gh` check fails
- **THEN** the exit status is 1 and the closing line reads `doctor found 1 problem: gh (each row's hint names the fix)`

#### Scenario: Warnings only
- **WHEN** ghostty is missing (a `warn`) and nothing fails
- **THEN** the exit status is 0
