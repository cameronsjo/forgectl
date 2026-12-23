## ADDED Requirements

### Requirement: Runs name an item as status does
`desk runs --json` and `desk show --json` SHALL give each desk item's `state` and `item_kind` with the values `desk status --json` gives as `state` and `kind`. For a log, `state` MUST be `running`, `done` or `unknown` and `item_kind` MUST be `""`. `live` and `kind` SHALL keep their values.

#### Scenario: Finished script
- **WHEN** a script item has finished and `desk runs --json` and `desk status --json` both list it
- **THEN** its `state` is `done` in both and `item_kind` equals status's `kind`, `script`, while `live` is still `ended` and `kind` still `desk`

#### Scenario: Replay
- **WHEN** `desk show NAME --json --at 1` replays a finished run
- **THEN** `state` is the state after that event, as `live` is, not `done`

#### Scenario: Replay of an item that never ran
- **WHEN** `desk show NAME --json --at 0` names a waiting, held or skipped item with no events
- **THEN** `state` is still the item's own, not `running`
