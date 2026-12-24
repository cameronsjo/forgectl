## ADDED Requirements

### Requirement: An ask back from a snooze says when
An open ask that was snoozed SHALL carry `resurfaced_at`, when its last snooze ended, and keep `at` as the time it was first asked; no other row carries `resurfaced_at`, and it MUST NOT change the row's `key` or its place in the order.

#### Scenario: Ask back from a snooze
- **WHEN** an ask made 8 days ago was snoozed for a week and the week has passed
- **THEN** its `--json` row has `at` 8 days ago and `resurfaced_at` when the snooze ended

#### Scenario: Ask never snoozed
- **WHEN** an open ask has no snooze
- **THEN** its `--json` row has no `resurfaced_at`
