## ADDED Requirements

### Requirement: Answer an ask from an app
`desk respond ASK-ID KIND [VALUE] --via app` SHALL record the response with `via` `app` and origin `operator`, and its notify line SHALL say it was answered in an app. `--via` MUST accept no other value. Without `--via`, `desk respond` SHALL keep recording origin `agent`.

#### Scenario: The operator answers in an app
- **WHEN** an app runs `desk respond ASK-ID reply --via app -- "use staging"` with no refused variable in its environment
- **THEN** the ask is answered, and the response has `via` `app` and origin `operator`

#### Scenario: Claiming another front end
- **WHEN** a caller runs `desk respond ASK-ID done --via ui`
- **THEN** it exits 2 and nothing is recorded

### Requirement: No app answer from an agent session
Before it reads the ask or contacts the asks host, `desk respond --via app` MUST exit 4 when its environment holds any variable `desk run` refuses, even with an empty value. The message MUST name every such variable, never a value, and MUST tell the caller not to retry. Nothing SHALL be recorded and nobody SHALL be notified.

#### Scenario: Agent answers its own ask as the operator
- **WHEN** a Claude Code session (with `CLAUDECODE=1`) runs `desk respond ASK-ID done --via app`
- **THEN** it exits 4 and the ask is still open

#### Scenario: Asks on another machine
- **WHEN** `FORGECTL_DESK_ASKS_HOST` is set and an agent session runs `desk respond ASK-ID done --via app`
- **THEN** it exits 4 here and no ssh call is made
