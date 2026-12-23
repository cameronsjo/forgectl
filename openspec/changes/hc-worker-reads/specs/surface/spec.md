## ADDED Requirements

### Requirement: Prompt checks do not need the history
Under hc, when `hc read` cannot return a live worker's history whole, `surface ready` and `surface brief` SHALL judge the screen alone, and MUST treat the worker as unreadable when hc cannot return the screen whole either. `surface wait` and `surface read`, which look for a REPORT line, MUST treat an incomplete history of a live worker as unreadable.

#### Scenario: History cut off, screen whole
- **WHEN** hc reports a live worker's history incomplete and its screen complete, and the screen shows the empty input prompt
- **THEN** `surface ready` reports ready and `surface brief` proceeds

#### Scenario: Report read on a cut-off history
- **WHEN** hc reports a live worker's history incomplete
- **THEN** `surface read --report` exits 1 as unreadable, never as "no report yet"
