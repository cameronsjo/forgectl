## MODIFIED Requirements

### Requirement: Open asks are rows
`attention list` SHALL add one row of kind `ask` for each open ask in the desk's asks log, at delay cost 4 and tier `count`, with the ask id as `tag` and its bucket as `bucket`. An answered ask MUST NOT appear, and a snoozed ask MUST NOT appear until its snooze ends. An open ask that was snoozed SHALL carry `resurfaced_at`, when its last snooze ended, and keep `at` as the time it was first asked; no other row carries `resurfaced_at`, and it MUST NOT change the row's `key` or its place in the order. `sources.asks` SHALL report the log as `ok`, `absent` or `error`.

#### Scenario: Snoozed ask
- **WHEN** an ask is snoozed for two hours
- **THEN** `list` shows no row for it until the two hours have passed, and then shows it again

#### Scenario: Ask back from a snooze
- **WHEN** an ask made 8 days ago was snoozed for a week and the week has passed
- **THEN** its `--json` row has `at` 8 days ago and `resurfaced_at` when the snooze ended

#### Scenario: Ask never snoozed
- **WHEN** an open ask has no snooze
- **THEN** its `--json` row has no `resurfaced_at`

#### Scenario: Answered ask
- **WHEN** an ask has a `done` response
- **THEN** `list` shows no row for it
