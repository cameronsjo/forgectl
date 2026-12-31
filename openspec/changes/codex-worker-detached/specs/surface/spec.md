## ADDED Requirements

### Requirement: Detached Codex workers get no mail
When `surface event --harness codex` reports a finished turn on a thread other than the one recorded for the worker, the worker SHALL be marked detached, and its recorded thread, state and watchers MUST NOT change. A message to a detached worker MUST stay queued and MUST NOT be handed to Codex. A finished turn on the recorded thread SHALL clear the mark and retry the messages queued for the worker without waiting for their backoff. Codex's title-generation notify MUST NOT mark a worker detached.

#### Scenario: Send after /new
- **WHEN** a Codex worker's operator runs `/new`, a turn finishes on the new thread, and `forgectl surface send <worker> "hello"` runs
- **THEN** the message is queued, the send exits 75, and nothing is sent to the abandoned thread

#### Scenario: Turn on the recorded thread
- **WHEN** a detached Codex worker finishes a turn on its recorded thread
- **THEN** the mark is cleared and its queued messages are sent to that thread
