## ADDED Requirements

### Requirement: Item detail names the outcome
`desk status NAME` SHALL print the item's shared status as `work_status`, with `work_on` and `work_reason` when set, matching `--json`'s `work`. When it prints an `events` path whose file does not exist yet, it MUST print `events_exists=false` after it.

#### Scenario: Failed run
- **WHEN** `desk status NAME` runs on a `done` item that exited 1
- **THEN** it prints `state=done`, `work_status=blocked` and `work_reason=failed: exit 1`

#### Scenario: Waiting item
- **WHEN** `desk status NAME` runs on an item that has not started
- **THEN** the `events=` line is followed by `events_exists=false`
