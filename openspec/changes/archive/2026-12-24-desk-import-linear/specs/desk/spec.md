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
Each imported ask SHALL carry a link to the issue whose fragment is the item's key. The key SHALL be made only from the text of the item's own line, link targets included, and MUST NOT depend on its bucket, order, nesting or any ticked box. An item whose key is already on an ask in the log MUST NOT be recorded again, whatever that ask's state. The output SHALL say it was already asked and that rewording asks again.

#### Scenario: Import twice
- **WHEN** the same text is imported again after one of its asks was answered
- **THEN** no ask is recorded

#### Scenario: Reworded item
- **WHEN** an item's own line changes and the text is imported again
- **THEN** the item is recorded as a new ask

#### Scenario: Moved item
- **WHEN** an imported item moves under another bucket's heading and the text is imported again
- **THEN** no ask is recorded, and the output lists the item as already asked

### Requirement: Import asks a repeated text once
When several items that have a bucket share a text, `desk import-linear` SHALL import the first and list the others as skipped, saying to word them differently.

#### Scenario: Repeated text
- **WHEN** `- [ ] Review PR` sits under both `## Now` and `## Coming`
- **THEN** one ask is recorded, in the `now` bucket, and the output lists the other item as skipped

### Requirement: Import keeps the open-ask limits
An import SHALL stop adding asks at the limits `desk ask` has, report the items left and exit 1. A later import SHALL add them.

#### Scenario: More items than the limit
- **WHEN** one asker with no open asks imports 22 items
- **THEN** 20 are recorded, 2 are reported as left, and the exit code is 1
