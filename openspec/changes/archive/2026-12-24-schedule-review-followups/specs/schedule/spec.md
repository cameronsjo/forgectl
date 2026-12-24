## ADDED Requirements

### Requirement: A skipped local time runs after the gap
When the clocks skip a job's `at` time, that day's slot SHALL be the first time after the gap, never an earlier one.

#### Scenario: Time the clocks skip
- **WHEN** a job sets `at = "02:30"` and the clocks go from 02:00 to 03:00 that day
- **THEN** its slot that day is 03:00, it runs once, and its next slot is 02:30 the day after

### Requirement: A withheld argument runs nothing
A `command` or `dry_run` element that holds `[redacted-arg]`, the text `import` prints in place of a withheld argument, MUST make the `[schedule]` section invalid.

#### Scenario: Argument not put back
- **WHEN** a block `schedule import` printed with `[redacted-arg]` is pasted as it is, and `schedule tick` runs
- **THEN** it exits 2 naming the job and the element, and starts no job

### Requirement: Run prints output as log does
`schedule run` SHALL print a job's output while the job runs, a line at a time, with the same escaping, withholding and line cut as `schedule log`. After a line over 1 MiB it SHALL print no more of the output and say that the rest is only in the log. The log file SHALL keep the output as the job wrote it.

#### Scenario: Output with a password and an escape sequence
- **WHEN** a job run by hand prints a `password=` line and a terminal control sequence
- **THEN** the line shows as `[redacted]` and the sequence is escaped

### Requirement: Withholding arguments is best effort
The help of `schedule list` and `schedule import` SHALL say that hiding credentials in a command is best effort.

#### Scenario: Help text
- **WHEN** `schedule list --help` or `schedule import --help` runs
- **THEN** it says a password in a form forgectl does not know is printed as it is
