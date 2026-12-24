## MODIFIED Requirements

### Requirement: Codes outside the table
Beyond the table, a verb SHALL exit only with: 75 when `desk watch` hits its deadline, `surface send` queues a message or `slot run` gets no slot; 79 when `desk watch --responses ASK-ID` finds the ask withdrawn by its asker; 130 when interrupted or a pick is cancelled; 141 when stdout closes; or a child's code from a pass-through verb (`launch`, `surface _exec`, `docs read`, `k8s`, `desk watch`, `slot run`). Its own errors MUST NOT use 126, 127 or 128 and above, apart from 130 and 141.

#### Scenario: Pass-through child code
- **WHEN** `forgectl k8s logs` runs and kubectl exits 3
- **THEN** forgectl exits 3

#### Scenario: Watched ask withdrawn
- **WHEN** `forgectl desk watch --responses ASK-ID` runs and the ask was withdrawn
- **THEN** forgectl exits 79

#### Scenario: No slot in time
- **WHEN** `forgectl slot run --wait 0 -- true` finds no free slot
- **THEN** forgectl exits 75
