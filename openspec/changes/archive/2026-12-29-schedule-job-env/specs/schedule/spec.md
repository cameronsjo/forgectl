## MODIFIED Requirements

### Requirement: Jobs are declared in config
Each `[[schedule.job]]` SHALL name a job (`name`: 1 to 40 of `a-z`, `0-9`, `-`, starting with a letter or digit, unique), a `command` argv array run without a shell, optional `env` (`KEY = "VAL"` environment overrides validated for identifier names and UTF-8 non-control values), and exactly one of `every` (a duration such as `30m`, `12h`, `7d`; 5 minutes to 366 days) and `at` (`HH:MM`, or weekdays and a time such as `sun 03:00` or `mon,thu 09:30`, in local time).

#### Scenario: Weekly job
- **WHEN** a job sets `at = "sun 03:00"`
- **THEN** its next run is the coming Sunday at 03:00 local time

#### Scenario: Defaults
- **WHEN** a job sets neither `dir` (absolute or `~/`) nor `timeout_seconds`
- **THEN** it runs in the home directory with a limit of 3600 seconds

#### Scenario: Job environment variables
- **WHEN** a job sets `env = { CUSTOM_VAR = "val" }`
- **THEN** its command runs with `CUSTOM_VAR=val` merged over the schedule agent's environment
- **AND** neither `forgectl config` nor `forgectl schedule list` displays `"val"`

### Requirement: Import refuses what a job cannot express
An entry with a setting a job cannot express SHALL be listed as not importable, naming the setting and never its value, and `import ID` MUST refuse it. A LaunchAgent whose `EnvironmentVariables` sets only `PATH` and/or `HOME` SHALL be importable with a note, while any other `EnvironmentVariables` key MUST remain refused without printing values. Differences in execution or withheld arguments SHALL be shown as notes.

#### Scenario: Hourly at a set minute
- **WHEN** a crontab line runs at `15 * * * *`
- **THEN** it becomes `every = "1h"`, with a note that the clock times are not kept

#### Scenario: Plist with PATH or HOME only
- **WHEN** a LaunchAgent sets `EnvironmentVariables` containing only `PATH` and/or `HOME`
- **THEN** it is listed as importable with a note that `EnvironmentVariables (PATH/HOME)` is not kept

#### Scenario: Plist with environment variables
- **WHEN** a LaunchAgent sets `EnvironmentVariables` containing any key other than `PATH` or `HOME`
- **THEN** it is listed as not importable, naming `EnvironmentVariables` and never its values

### Requirement: A withheld argument runs nothing
A `command`, `dry_run`, or `env` value that holds `[redacted-arg]`, the text `import` prints in place of a withheld value, MUST make the `[schedule]` section invalid.

#### Scenario: Argument not put back
- **WHEN** a block `schedule import` printed with `[redacted-arg]` is pasted as it is, and `schedule tick` runs
- **THEN** it exits 2 naming the job and the element, and starts no job
