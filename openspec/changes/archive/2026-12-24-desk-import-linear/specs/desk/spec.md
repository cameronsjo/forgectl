## ADDED Requirements

### Requirement: Import asks from a checklist issue
`desk import-linear ISSUE-URL` SHALL read a Linear issue's description as markdown, from stdin or `--file`, and record one ask for each unchecked checklist item. The item's line SHALL become the title and the lines nested under it the steps. A ticked item MUST NOT become an ask. It MUST NOT contact Linear, and MUST NOT read or store a Linear credential.

#### Scenario: Unchecked and ticked items
- **WHEN** the text holds `- [ ] Approve the key` and `- [x] Done already` under `## Now`
- **THEN** one ask titled `Approve the key` is recorded in the `now` bucket

#### Scenario: No checklist
- **WHEN** the text holds no checklist item
- **THEN** nothing is recorded and the exit code is 1

#### Scenario: Commented-out item
- **WHEN** an unchecked item sits inside a multi-line HTML comment
- **THEN** no ask is recorded for it

### Requirement: Import buckets come from headings
The nearest heading above an item that names a bucket, by its label or its name, SHALL pick the ask's bucket. An item under no such heading SHALL be left out and listed, unless `--bucket` names a bucket for it.

#### Scenario: Another heading
- **WHEN** an unchecked item sits under `## Acceptance criteria` and `--bucket` is not given
- **THEN** no ask is recorded for it, and the output lists it with its heading

### Requirement: Import does not repeat an ask
Each imported ask SHALL carry a link to the issue whose fragment identifies the item. An item whose link is already on an ask in the log MUST NOT be recorded again, whatever that ask's state.

#### Scenario: Import twice
- **WHEN** the same text is imported again after one of its asks was answered
- **THEN** no ask is recorded

#### Scenario: Reworded item
- **WHEN** an item's own line changes and the text is imported again
- **THEN** the item is recorded as a new ask

#### Scenario: Nested item removed
- **WHEN** a nested item is removed and a later item that is not nested has the same text
- **THEN** no ask is recorded for the later item again

### Requirement: Import keeps the open-ask limits
An import SHALL stop adding asks at the limits `desk ask` has, report the items left and exit 1. A later import SHALL add them.

#### Scenario: More items than the limit
- **WHEN** one asker with no open asks imports 22 items
- **THEN** 20 are recorded, 2 are reported as left, and the exit code is 1
