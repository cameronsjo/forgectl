## MODIFIED Requirements

### Requirement: Bounded list output
`--limit N` SHALL keep the first N rows; `--limit 0` keeps every row. The human table MUST default to 100 rows and print a `showing N of M` hint on stderr when cut. With `--json`, no `--limit` keeps the bare array; any `--limit` SHALL emit `{truncated,total,shown,limit,hint,notes,github,items}` in that key order. `--fields` (with `--json`) SHALL keep only named row keys in order; an unknown name MUST exit 2 listing valid names. `--fields` without `--json` and a negative `--limit` MUST exit 2.

#### Scenario: Bounded JSON
- **WHEN** the inventory has 120 rows and the operator runs `projects list --json --limit 50`
- **THEN** stdout is one object with `truncated: true`, `total: 120`, `shown: 50`, a `hint`, and 50 `items`
- **AND** `github` says how old the GitHub rows are

#### Scenario: Unknown field
- **WHEN** the operator passes `--fields host,bogus`
- **THEN** the command exits 2 and lists the valid field names
