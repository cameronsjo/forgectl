## ADDED Requirements

### Requirement: Failure code for a refused setting
Under `--json`, `sweep` SHALL report `code` `not_configured` when unset keys are the only problem with its settings, and `usage_error` when any key or flag has an unusable value.

#### Scenario: Only keys are missing
- **WHEN** `forgectl sweep --json` runs with no owner configured and every other key valid
- **THEN** it exits 2 with code `not_configured`

#### Scenario: A key is missing and a flag is bad
- **WHEN** `forgectl sweep --json --briefs relative` runs with no owner configured
- **THEN** it exits 2 with code `usage_error`
