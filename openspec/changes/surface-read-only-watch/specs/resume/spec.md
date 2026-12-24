## ADDED Requirements

### Requirement: Read-only worker sessions are not resumed
`forgectl resume` MUST refuse the session of a `surface launch --read-only` worker with exit 2, with `--fork` and `--dry-run` too, whether the worker is running or its ledger row is gone. It MUST also refuse with exit 2 when it cannot read the record of such sessions. The launch MUST record the session before the worker starts, and MUST NOT start the worker when it cannot. `resume restart` MUST report such a session as skipped and MUST NOT signal it.

#### Scenario: Closed worker
- **WHEN** `surface close watch` has removed a read-only worker's row and the operator resumes its session
- **THEN** the command exits 2 and claude is not started

#### Scenario: Fork
- **WHEN** the operator passes `--fork` for a read-only worker's session
- **THEN** the command exits 2 and claude is not started

#### Scenario: Restart of an outdated worker
- **WHEN** `resume restart --outdated` finds a read-only worker's session
- **THEN** the session is reported skipped and keeps running
