## MODIFIED Requirements

### Requirement: Bounded list output
`--limit N` SHALL keep the first N rows sorted by host, repo, number; `--limit 0` keeps every row. The human table MUST default to 100 rows with a `showing N of M` stderr hint when cut. With `--json`, any `--limit` SHALL emit `{truncated,total,shown,limit,hint,notes,items}` with `items` last and `notes` carrying the stderr notes; no `--limit` keeps the bare array. `--fields` SHALL project row keys; an unknown name, no `--json`, or a negative `--limit` MUST exit 2.

#### Scenario: Source-side truncation is visible on stdout
- **WHEN** a GitHub search is capped upstream and the operator runs `review --json --limit 0`
- **THEN** the object has `truncated: false` and its `notes` carries the "results may be truncated" note

#### Scenario: Unknown field
- **WHEN** the operator runs `review --json --fields bogus`
- **THEN** it exits 2, stdout is empty, and stderr is one object with code `usage_error` that lists the valid names
