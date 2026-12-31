# schedule Specification

## Purpose
`forgectl schedule` runs the recurring jobs a machine's `config.toml` declares, from one launchd agent or systemd user timer, records how each run ended, and shows existing LaunchAgents and crontab entries as jobs to declare.

## Requirements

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

### Requirement: An invalid section runs nothing
A `[schedule]` section that does not validate, or that holds an unknown key, MUST make every `schedule` verb that reads the jobs exit 2 with an error naming the job or key, and MUST run nothing.

#### Scenario: Misspelled key
- **WHEN** a job sets `evry = "7d"` and `forgectl schedule tick` runs
- **THEN** it exits 2 naming the unknown key and starts no job

### Requirement: A config others can write runs nothing
`schedule tick` and `schedule run` MUST exit 2, running nothing, when `config.toml` is not owned by the user or root, or is writable by group or other. `tick` and `run` MUST judge the file again just before each job. No forgectl command SHALL rewrite such a file while it declares a job, since the rewritten file is private and its jobs would then run.

#### Scenario: World-writable config
- **WHEN** `config.toml` declares a due job and has mode 0666
- **THEN** `schedule tick` exits 2 naming the file and its mode, and starts no job

#### Scenario: Init on a config others can write
- **WHEN** `config.toml` declares a job and has mode 0664, and `forgectl init` is run
- **THEN** it fails naming the file, and the file's bytes and mode are unchanged

### Requirement: Destructive jobs run dry until enabled
While a job with `destructive = true` does not also set `enabled = true`, its runs SHALL execute its `dry_run`, a whole command, instead of `command`. Both MUST be run as written: forgectl never adds to or edits a command. A destructive job with neither `dry_run` nor `enabled = true` MUST be refused, as MUST a `dry_run` equal to `command`, and `enabled` or `dry_run` on a job that is not destructive.

#### Scenario: Not enabled yet
- **WHEN** a job has `command = ["npm", "run", "prune"]`, `destructive = true` and `dry_run = ["npm", "run", "prune", "--", "--dry-run"]`
- **THEN** its runs execute `npm run prune -- --dry-run` and `schedule list` shows its mode as `dry-run`

#### Scenario: Dry run that is the real command
- **WHEN** a destructive job's `dry_run` equals its `command`
- **THEN** the config is refused and nothing runs

### Requirement: Due jobs run once per slot
`forgectl schedule tick` SHALL run each due job, one at a time in config order. A job is due when the first slot after its last start has passed. Slots missed while the machine slept MUST produce one run, not one each. The first tick that sees a job, or a changed schedule on one, MUST record it and not run it. Each job's config MUST be read again just before it runs. `tick` SHALL exit 0 when it could do its work, whether or not a job failed, since the failure is recorded.

#### Scenario: Asleep through three slots
- **WHEN** a daily job's machine sleeps for three days and then wakes
- **THEN** the next tick runs the job once

#### Scenario: Switched back to dry runs during a tick
- **WHEN** `enabled` is removed from a destructive job while the tick runs an earlier job
- **THEN** that same tick runs the job's `dry_run`

#### Scenario: Clock was ahead
- **WHEN** a daily job ran while the clock was a year ahead, and the clock is then put right
- **THEN** the next tick counts its next slot from now, not from the recorded time

#### Scenario: Newly declared
- **WHEN** a job is added and the next tick runs
- **THEN** the job does not run until its first slot after that tick

### Requirement: Runs are bounded
A run SHALL get no terminal input, and SHALL be ended when it passes `timeout_seconds` or forgectl is told to stop: SIGTERM to its process group, then SIGKILL after 10 seconds. Processes left in that group when the command exits MUST be ended the same way. Runs MUST NOT overlap, whether started by the agent or by hand.

#### Scenario: Timeout
- **WHEN** a job runs past its `timeout_seconds`
- **THEN** its process group is ended, its outcome is `timeout`, and the tick goes on to the next job

### Requirement: Runs are recorded
Each run's start, end, mode, exit code, trigger and outcome (`ok`, `failed`, `timeout`, `interrupted`) SHALL be recorded, and its output appended to that job's log (mode 0600), cut at 10 MiB a run and rotated past 1 MiB.

#### Scenario: Killed mid-run
- **WHEN** the machine loses power during a run
- **THEN** the next tick records that run as `interrupted` and does not start the job again before its next slot

### Requirement: Run one job by hand
`forgectl schedule run NAME` SHALL run the job now, in the mode its config gives, or as a dry run with `--dry-run`. It SHALL print the job's output, exit 0 when the job succeeds, 1 when it does not, and 2 for an unknown name or a `--dry-run` on a job with no `dry_run`.

A `--dry-run` of an enabled job MUST NOT count as its last run.

#### Scenario: Dry run of an enabled job
- **WHEN** an enabled weekly job is run by hand with `--dry-run` a day before its slot
- **THEN** its live run still happens at that slot

#### Scenario: Job fails
- **WHEN** the job exits 3
- **THEN** `schedule run` exits 1 and `schedule list` shows exit code 3

### Requirement: List and log
`forgectl schedule list` SHALL show each declared job with its command, schedule, mode, last run, exit code and next run, and whether the agent is installed and loaded. An argument shaped like a credential MUST be withheld and marked, never dropped. `--json` SHALL print the same as one object `{"agent", "jobs"}`. `forgectl schedule log NAME` SHALL print the end of the job's log with terminal control sequences escaped and credential-shaped lines withheld.

#### Scenario: Command is visible
- **WHEN** a dry-run job is listed
- **THEN** the row shows the argv that will run, which is its `dry_run`

### Requirement: One agent per machine
`forgectl schedule install` SHALL install one agent that runs `schedule tick` every five minutes: a LaunchAgent on macOS, a systemd user timer on Linux. It MUST be safe to repeat, and MUST refuse a temporary `go run` build. `--dry-run` SHALL print what would be written and change nothing. `uninstall` SHALL unload and remove it and leave the jobs, state and logs. On any other system both MUST exit 2.

#### Scenario: Install twice
- **WHEN** `schedule install` runs again with nothing changed
- **THEN** it reports the agent is already installed and exits 0

### Requirement: Import existing jobs
`forgectl schedule import` SHALL list the user's LaunchAgents and crontab entries, each with an id and either the job it would become or the reason it cannot be imported. `import ID` SHALL print the config block to paste, with a note when `config.toml` already declares a job of that name, and then say in words how to switch the original entry off once the new job has run. `--json` SHALL carry both too.

#### Scenario: Preview a LaunchAgent
- **WHEN** `schedule import com.example.prune` runs
- **THEN** it prints a `[[schedule.job]]` block and the `launchctl bootout` command that unloads the original, and config and the LaunchAgent are as they were

### Requirement: Import only reads
`schedule import`, with and without an id, MUST NOT change `config.toml`, a crontab or a LaunchAgent, or load or unload anything.

#### Scenario: No apply
- **WHEN** `schedule import ID --apply` runs
- **THEN** it fails on the unknown flag and changes nothing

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

### Requirement: Import names where a job runs differently
Each importable entry MUST carry a note that processes the command leaves in the background are ended when it exits. On Linux each MUST also carry a note that a user timer stops at logout unless linger is on, naming `loginctl enable-linger` and whether linger is on now, or that this could not be read.

#### Scenario: Linger is off
- **WHEN** a crontab entry is listed on Linux and the user's linger is off
- **THEN** its notes say the timer stops at logout, name `loginctl enable-linger`, and say linger is off now

### Requirement: A skipped local time runs after the gap
When the clocks skip a job's `at` time, that day's slot SHALL be the first time after the gap, never an earlier one.

#### Scenario: Time the clocks skip
- **WHEN** a job sets `at = "02:30"` and the clocks go from 02:00 to 03:00 that day
- **THEN** its slot that day is 03:00, it runs once, and its next slot is 02:30 the day after

### Requirement: A withheld argument runs nothing
A `command`, `dry_run`, or `env` value that holds `[redacted-arg]`, the text `import` prints in place of a withheld value, MUST make the `[schedule]` section invalid.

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
