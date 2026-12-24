## RENAMED Requirements

- FROM: `### Requirement: menu reads only git files and the review store`
- TO: `### Requirement: menu reads only local state`

## MODIFIED Requirements

### Requirement: menu reads only local state
The status line SHALL come from the checkout's `.git` files, the PR review store, the desk and the desk's asks log, all read locally under the hub's short time budget. `menu` MUST NOT use the network, and the review store, the desk and the asks log MUST be read only when they already exist, without creating or changing anything. It MUST NOT wait for a lock; a running desk item's lock MAY be tried once, without blocking, to see whether its run is alive.

#### Scenario: No review store yet
- **WHEN** no review was ever started, so there is no review store
- **THEN** `menu --json` reports `header.reviews` as `null`, never a zero count, and no store is created

#### Scenario: No desk yet
- **WHEN** there is no desk directory
- **THEN** `menu --json` reports `header.desk` and `header.asks` as `null`, and no desk is created

## ADDED Requirements

### Requirement: Status line leads with what waits
When a desk item waits or a desk ask is open, the hub's status line SHALL start with the counts and the command that opens them: `forgectl desk` when only items wait, `forgectl desk ui` when an ask is open. With nothing waiting, or when a source was not read, the status line MUST leave that count out and MUST NOT say that nothing waits. `menu --json` SHALL carry the counts as `header.desk.waiting` and `header.asks.open`, and `header.desk` or `header.asks` MUST be `null` when it was not read.

#### Scenario: One waiting item
- **WHEN** one desk item waits, no ask is open, and `forgectl menu` runs
- **THEN** its first line starts with `forgectl · desk: 1 waiting → forgectl desk`

#### Scenario: Asks on another host
- **WHEN** `FORGECTL_DESK_ASKS_HOST` names a host and no desk directory variable is set
- **THEN** `header.asks` is `null` and the status line has no ask count

### Requirement: Root help fits the terminal
On a terminal, root help SHALL wrap a command or flag description that would run past the terminal's width, and MUST start each further line in the description column. When fewer than 20 columns are left for descriptions, or when stdout is not a terminal, rows MUST be printed whole.

#### Scenario: Laptop split
- **WHEN** `forgectl --help` runs in an 80-column terminal
- **THEN** no line is wider than 80 columns and no description line starts left of the description column
