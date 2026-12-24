# events Specification

## Purpose
The typed events forgectl records and the per-session feeds a Claude Code session reads them from: transitions of the workers a session launched.

## Requirements

### Requirement: Worker event kinds
forgectl SHALL record `worker.done` when a worker's turn ends with a REPORT line whose brief marker is not among the last 32 it reported in this launch, `worker.blocked` when the worker waits on a dialog or an API error ends its turn, and `worker.idle` when a turn ends with neither. A REPORT line SHALL count only as the last line of the turn's final message, blank lines aside, or as the first line of its last paragraph, where paragraphs are separated by blank lines.

#### Scenario: Worker reports
- **WHEN** a claude worker `w1` ends a turn whose final message's last paragraph starts with its brief's REPORT line
- **THEN** one `worker.done` event naming `w1` is recorded

#### Scenario: Report right after other text
- **WHEN** `w1` ends a turn whose final message's last line is its brief's REPORT line, with no blank line before it
- **THEN** one `worker.done` event naming `w1` is recorded

#### Scenario: Repeated report
- **WHEN** `w1` ends a later turn with the same REPORT line, even after reporting another brief in between
- **THEN** a `worker.idle` event is recorded and no second `worker.done`

#### Scenario: Quoted brief
- **WHEN** `w1` ends a turn whose final message quotes a REPORT line anywhere but as its last line or at the start of its last paragraph
- **THEN** a `worker.idle` event is recorded and no `worker.done`

#### Scenario: Permission prompt
- **WHEN** a permission prompt in `w1` waits with nobody typing
- **THEN** a `worker.blocked` event naming `w1` is recorded

### Requirement: Worker exit events
When a worker's program ends, forgectl SHALL record `worker.done` for exit 0 or 130 and `worker.blocked` for any other exit. A worker still waiting after a dialog or a failed turn MUST record `worker.blocked` for exit 0 and 130 too. A program ended by SIGHUP or SIGTERM, and one whose worker is idle after a latest turn that brought a new report, MUST record no event for the exit.

#### Scenario: Crash
- **WHEN** `w1`'s program exits 1 in the middle of a turn
- **THEN** a `worker.blocked` event naming `w1` is recorded

#### Scenario: Crash after a later turn with no report
- **WHEN** `w1` reported, ended a later turn with no new report, and its program then exits 1
- **THEN** a `worker.blocked` event naming `w1` is recorded

#### Scenario: Quit while waiting
- **WHEN** an API error ended `w1`'s turn and its program then exits 0
- **THEN** a `worker.blocked` event naming `w1` is recorded and no `worker.done`

### Requirement: Worker events go to the owning coordinator
A worker event SHALL be written to the machine log and to the feed of the Claude session that launched the worker, and MUST NOT be written to any other feed. The worker's name and that session's id MUST come from the row the launch recorded. An event from another launch of the same name, or from a session the worker itself launched, MUST record nothing. A worker whose launching session is unknown SHALL record nothing.

#### Scenario: Two coordinators
- **WHEN** sessions A and B each run a worker and A's worker finishes
- **THEN** `events feed --session A` shows `worker.done` and `events feed --session B` does not

### Requirement: A failed feed write stays owed
forgectl SHALL save each hook-made worker event as owed in the same roster write as the state change that made it, and SHALL clear it only after the feed write succeeds. The worker's next hook event and its program's exit, whatever the code, MUST write owed events first, several of one kind as one event. A repeated event is preferred to a lost one, so an event MAY be written twice when clearing it fails.

#### Scenario: Retried hook
- **WHEN** the feed write for `w1`'s `worker.done` fails and the same hook runs again
- **THEN** one `worker.done` event naming `w1` is recorded

#### Scenario: Exit after a failed write
- **WHEN** the feed write for `w1`'s `worker.done` fails and its program then exits
- **THEN** one `worker.done` event naming `w1` is recorded

### Requirement: Worker events carry a name only
A worker event SHALL carry a seq, a time, a kind and the worker's name, and MAY carry a repository and PR number, both or neither. It MUST NOT carry a head, a check rollup or review counts. The name MUST be a valid worker name other than `forgectl`. A `pr.*` event MUST NOT name a worker. Every field MUST be validated before a line is written and after it is read. No text a worker wrote SHALL be stored.

#### Scenario: Words in the report
- **WHEN** a worker's REPORT line holds a summary
- **THEN** the recorded event holds the kind and the worker's name, and none of the summary
