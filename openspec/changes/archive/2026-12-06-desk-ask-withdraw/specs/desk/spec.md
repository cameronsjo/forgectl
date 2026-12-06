## ADDED Requirements

### Requirement: Withdraw an ask
`desk withdraw ASK-ID --reason TEXT` SHALL close an open or snoozed ask in state `withdrawn`. A withdrawal MUST NOT be an answer: every later response SHALL be refused, no notify SHALL be sent, and `withdrawn` MUST NOT be a kind that `desk respond`, `--allow` or an operator front end can produce. `--reason` is required, one line of at most 500 characters.

#### Scenario: Respond after withdraw
- **WHEN** an ask has been withdrawn and `desk respond ASK-ID done` runs
- **THEN** it exits 1 and the ask stays withdrawn

#### Scenario: Withdrawn is not a response kind
- **WHEN** `desk respond ASK-ID withdrawn` runs
- **THEN** it exits 2 and nothing is recorded

### Requirement: Only the asker withdraws
`desk ask` SHALL store an asker token derived from `$CLAUDE_CODE_SESSION_ID`, never from a flag. `desk withdraw` SHALL refuse with exit 4 when the caller's token differs from the stored one, when the caller has no session id, or when the ask stored no token, unless `--from-other` is passed. A `--from-other` withdrawal SHALL be recorded as such and shown with the withdrawal.

#### Scenario: Another session
- **WHEN** a session other than the asker runs `desk withdraw ASK-ID --reason x`
- **THEN** it exits 4 and the ask stays open

#### Scenario: Through the asks host
- **WHEN** `FORGECTL_DESK_ASKS_HOST` is set and another session runs `desk withdraw`
- **THEN** the host checks the token the client sent as `FORGECTL_DESK_ASKER` and the exit code is 4

### Requirement: A watcher fails closed on withdraw
`desk watch --responses ASK-ID` SHALL print the withdrawal as a JSON line with state `withdrawn` and exit 79 when the ask is withdrawn.

#### Scenario: Watch a withdrawn ask
- **WHEN** an ask is withdrawn and its asker runs `desk watch --responses ASK-ID`
- **THEN** stdout carries a line with `"state":"withdrawn"` and the reason, and the exit code is 79

### Requirement: Withdrawals are visible
A withdrawal SHALL show with its reason in `desk asks --all`, `desk asks ASK-ID`, `desk ui` and the `desk serve` history. Withdrawn asks MUST NOT count against the open-ask limits.

#### Scenario: Limit after withdraw
- **WHEN** an asker is at its open-ask limit and withdraws one ask
- **THEN** its next `desk ask` is recorded
