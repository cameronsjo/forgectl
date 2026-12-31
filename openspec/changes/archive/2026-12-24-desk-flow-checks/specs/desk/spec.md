## ADDED Requirements

### Requirement: Flowchart draws a retry check
A lens's `[[step]]` MAY set `retry` (1 to 99), a question in `check`, and a `label`. The flowchart SHALL name the step by its label, and SHALL draw a decision after a step with `retry` whose "no" branch loops back to it and says how many retries were used. A step that starts again in the same run counts as a retry. The view MUST NOT stop or change the run. `check` without `retry` MUST be refused.

#### Scenario: One retry used
- **WHEN** a step with `check = "tests pass?"` and `retry = 2` started, failed and started again
- **THEN** the chart draws `tests pass?` after it with `retry 1 of 2`

#### Scenario: App restarted into the same log
- **WHEN** the run ended and the step starts again
- **THEN** the start is not counted as a retry

### Requirement: Flowchart shows a lens's counters
A lens MAY list up to 8 `[[counter]]` fields. The flowchart SHALL show the sum of each field's whole numbers of zero or more over the run's events shown, and with `rate = true` the sum per minute. A start after the run's end begins a new sum. A window too short for the timeline MAY leave the counters out. A counter whose field no event carries SHALL be left out.

#### Scenario: Totals
- **WHEN** two events carry `requests` 10 and 20 in a finished run that lasted two minutes, and the counter has `rate = true`
- **THEN** the chart shows `requests 30 (15/min)`

### Requirement: A lens can set the layout
A lens's top-level `layout`, `list` or `flow`, SHALL set how `desk show --live` draws its runs when `--layout` is not given. `--layout` SHALL override it.

#### Scenario: Lens asks for the flowchart
- **WHEN** the lens has `layout = "flow"` and `desk show --live` runs with no `--layout`
- **THEN** the flowchart is drawn
