## MODIFIED Requirements

### Requirement: Queue order
`forgectl attention list` SHALL order rows by delay cost: 1 a blocked worker, 2 a waiting desk item, 3 a `marker-clean` PR, 4 an open desk ask; ties go oldest first. `--json` MUST print `{"rows": [...], "skipped": N, "sources": {...}}` with `sources` reporting `desk`, `asks`, `herdr`, `core` and `sweep`. It MUST NOT report a `drain` source or list a `drain` row.

#### Scenario: Desk item and ask
- **WHEN** the queue holds a waiting desk item and an open ask
- **THEN** the desk row is listed before the ask row

#### Scenario: All clear
- **WHEN** nothing waits and every source was read or has nothing yet
- **THEN** `rows` is `[]`, every source reads `ok` or `absent`, and there is no `drain` key

#### Scenario: Status file of the removed drain
- **WHEN** the state directory still holds a `drain.json`
- **THEN** `list` does not read it, and its rows and sources are the same as without it
