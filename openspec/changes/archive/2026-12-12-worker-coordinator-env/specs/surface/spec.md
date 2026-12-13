## ADDED Requirements

### Requirement: Workers can message their coordinator
A worker launch run from a Claude session SHALL record that session as `coordinator`, and the worker under its own name, in the session's mail roster before the worker starts. It MUST set `FORGECTL_WORKER` to the worker's name and `FORGECTL_LEDGER` to that ledger in the worker's environment, over the profile's env. A roster that cannot be written SHALL be a note on stderr and MUST NOT stop the launch.

#### Scenario: Worker wakes its coordinator
- **WHEN** a worker launched from a Claude session with `--surface hc` runs `forgectl surface send coordinator "DONE"`
- **THEN** the message is posted to the launching session's inbox, from the worker's name, and the send exits 0

### Requirement: Worker with no coordinator
A worker launch run outside a Claude session MUST add neither `FORGECTL_WORKER` nor `FORGECTL_LEDGER`, because that launcher has no inbox to reach.

#### Scenario: Launcher without an inbox
- **WHEN** a worker launched from a plain shell runs `forgectl surface send coordinator "DONE"`
- **THEN** the send exits 2 and says the worker has no coordinator to message

### Requirement: Relaunched name starts with no mail
A worker launch from a Claude session MUST mark messages still queued for an earlier worker of the same name as failed, so the new worker never receives them.

#### Scenario: Name reused
- **WHEN** a message to worker `x` is still queued and a new worker `x` launches
- **THEN** the message is marked failed and is not delivered to the new worker

### Requirement: Reserved worker names
A worker launch MUST refuse the names `coordinator` and `forgectl`, which the mail roster reserves.

#### Scenario: Reserved name
- **WHEN** a worker launch is given `--name coordinator`
- **THEN** it exits 2 and creates nothing
