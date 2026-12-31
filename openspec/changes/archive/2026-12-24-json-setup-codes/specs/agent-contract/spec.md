## MODIFIED Requirements

### Requirement: JSON failure object on stderr
When a `--json` verb fails before emitting its verdict, stdout MUST stay empty and stderr MUST carry exactly one JSON object on one line, `{"error","code","path"}`, with all three keys present. `code` SHALL be `not_configured` or `unavailable` where the requirement for that code applies, else `usage_error` when nothing was attempted (`unknown_command` when the verb named does not exist), else `failed`; `path` is `""` unless one resolved file is to blame.

#### Scenario: Bad flag with --json
- **WHEN** `forgectl status --json --bogus` is run
- **THEN** stdout is empty and the last line of stderr is one object with `code` `usage_error`
- **AND** the exit status is 2

#### Scenario: Bad flag before --json
- **WHEN** `forgectl status --bogus --json` is run
- **THEN** the failure is still reported as the JSON object, even though parsing stopped before `--json`

#### Scenario: Missing setup found by the verb
- **WHEN** `forgectl surface list --json` runs with no `hc` on `PATH`
- **THEN** the object's `code` is `not_configured` and the exit status is 2

## ADDED Requirements

### Requirement: not_configured for missing setup
Under `--json`, a verb that fails because a required setting is unset or a program it runs is not on `PATH` SHALL report `code` `not_configured`. The exit status MUST be the one the same failure has without this code. `env check` and the `docs` verbs keep their own codes.

#### Scenario: No DSN
- **WHEN** `forgectl sessions last REPO --json` runs with no concordance DSN configured
- **THEN** the object's `code` is `not_configured` and the exit status is 2

#### Scenario: gh is not installed
- **WHEN** `forgectl pr prs --json` runs with no `gh` on `PATH`
- **THEN** the object's `code` is `not_configured` and the exit status is 1

### Requirement: unavailable for a service that did not answer
Under `--json`, a verb that fails because a configured service did not answer SHALL report `code` `unavailable` and MUST NOT use the reserved exit 5. A service that answered with a refusal (a rejected credential, a rate limit) and a failure with mixed causes MUST report `failed`.

#### Scenario: Database down
- **WHEN** `forgectl sessions last REPO --json` runs and the configured database refuses the connection
- **THEN** the object's `code` is `unavailable` and the exit status is 1

#### Scenario: gh is not signed in
- **WHEN** `forgectl pr prs --json` runs and every query fails because `gh` is not signed in
- **THEN** the object's `code` is `failed` and the exit status is 1
