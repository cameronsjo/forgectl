## MODIFIED Requirements

### Requirement: JSON failure object on stderr
When a `--json` verb fails before emitting its verdict, stdout MUST stay empty and stderr MUST carry exactly one JSON object on one line, `{"error","code","path"}`, with all three keys present. `code` SHALL be `usage_error` when nothing was attempted (`unknown_command` when the verb named does not exist) and `failed` otherwise, so a verb that itself refuses its call or setup with exit 2 MUST report `usage_error` (a pre-verb setup failure reports `failed`); `path` is `""` unless one resolved file is to blame.

#### Scenario: Bad flag with --json
- **WHEN** `forgectl status --json --bogus` is run
- **THEN** stdout is empty and the last line of stderr is one object with `code` `usage_error`
- **AND** the exit status is 2

#### Scenario: Bad flag before --json
- **WHEN** `forgectl status --bogus --json` is run
- **THEN** the failure is still reported as the JSON object, even though parsing stopped before `--json`

#### Scenario: Missing setup found by the verb
- **WHEN** `forgectl surface list --json` runs with no `hc` on `PATH`
- **THEN** the object's `code` is `usage_error` and the exit status is 2
