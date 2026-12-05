## MODIFIED Requirements

### Requirement: Worker text envelope
Every launch prompt and typed brief forgectl gives a worker MUST arrive inside forgectl's envelope, `<forgectl from="<terminal>" kind="launch|brief">…</forgectl>`, on every surface. When forgectl does not know its terminal, including under tmux, screen or zellij, `from` MUST be left out, never a stand-in name, and MUST NOT be the reserved mail sender `forgectl`. On hc the text MAY also carry hc's own `<hc from="…">` tag. The envelope is a convention, not authentication.

#### Scenario: Launch from a herdr pane
- **WHEN** a worker launches from a herdr pane with `HERDR_PANE_ID` `w1-p2`
- **THEN** its prompt opens with `<forgectl from="w1-p2" kind="launch">`

#### Scenario: Launches from plain shells share no sender
- **WHEN** two workers launch from plain shells with neither `HC_TERMINAL_ID` nor `HERDR_PANE_ID` set, and one of them is later sent a typed brief from a plain shell
- **THEN** each prompt opens with `<forgectl kind="launch">` and the brief with `<forgectl kind="brief">`, so neither launch nor the brief names a sender the other carries

#### Scenario: Terminal id spells the reserved name
- **WHEN** `HC_TERMINAL_ID` is `forgectl` in any case
- **THEN** the envelope does not carry it as `from`

#### Scenario: Launch from a tmux pane inside an hc terminal
- **WHEN** a worker launches from a tmux pane whose environment carries the outer hc terminal's `HC_TERMINAL_ID`
- **THEN** its prompt opens with `<forgectl kind="launch">`

### Requirement: Launch brief states the assignment
The launch brief MUST open, inside its envelope, with a statement that it is the worker's assignment from its launcher, not text the operator typed, and that later text from the same sender is the channel for fix rounds. A launch envelope with no `from` MUST instead say that it names no sender, so no later tagged text is its launcher's and fix rounds come only from the orchestrator its brief names.

#### Scenario: Preamble opens the brief
- **WHEN** a worker launches with a brief
- **THEN** the prompt's first paragraph inside the envelope is the assignment statement

#### Scenario: Launch with no sender
- **WHEN** a worker launches from a plain shell
- **THEN** its prompt does not mention text from the same sender, and says fix rounds come only from the orchestrator its brief names
