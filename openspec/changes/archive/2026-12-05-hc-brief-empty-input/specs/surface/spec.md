## ADDED Requirements

### Requirement: hc brief empty input after the Escape
Under hc, after the Escape and before recording the brief, `surface brief` SHALL read the worker's screen again until it shows the harness's input prompt with the input box empty, for a bounded wait. When the box does not read empty within that wait, or a dialog shows, it MUST refuse at step `input` naming the worker, MUST NOT send or record the brief, and MUST NOT quote the box's text.

#### Scenario: A draft in the input box after the Escape
- **WHEN** an hc worker passed the brief's checks and, after the Escape, its input box holds text that does not clear within the bounded wait
- **THEN** `surface brief` reports `refused` at step `input`, naming the worker, and sends and records nothing

#### Scenario: The input box clears within the wait
- **WHEN** an hc worker's input box shows text right after the Escape and reads empty before the wait ends
- **THEN** `surface brief` records the brief and sends it

#### Scenario: A dialog after the Escape
- **WHEN** an hc worker's screen shows a dialog after the Escape
- **THEN** `surface brief` reports `refused` at step `input` at once, naming the dialog, and sends and records nothing
