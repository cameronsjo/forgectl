## MODIFIED Requirements

### Requirement: Worker text envelope
Every launch prompt and typed brief forgectl gives a worker MUST arrive inside forgectl's envelope, naming its sender when forgectl knows it: `<forgectl from="<terminal>" kind="launch|brief">…</forgectl>`, on every surface. On hc the text MAY also carry hc's own `<hc from="…">` tag around it. The envelope is a convention, not authentication.

#### Scenario: Launch from a herdr pane
- **WHEN** a worker launches from a herdr pane with `HERDR_PANE_ID` `w1-p2`
- **THEN** its prompt opens with `<forgectl from="w1-p2" kind="launch">`

## ADDED Requirements

### Requirement: Envelope sender is never guessed
When forgectl does not know the launching terminal, or the terminal id fails validation, the envelope MUST carry no `from` attribute. forgectl MUST NOT write its reserved name `forgectl`, in any case, into `from` as a launcher identity.

#### Scenario: Launch from a plain shell
- **WHEN** a worker launches from a shell where neither `HC_TERMINAL_ID` nor `HERDR_PANE_ID` is set
- **THEN** its prompt opens with `<forgectl kind="launch">`, with no `from` attribute

#### Scenario: Terminal id fails validation
- **WHEN** `surface brief` runs where `HC_TERMINAL_ID` is `forgectl` or holds a quote, and no herdr pane id is set
- **THEN** the typed line opens with `<forgectl kind="brief">`, with no `from` attribute
