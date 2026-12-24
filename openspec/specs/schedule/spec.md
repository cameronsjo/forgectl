# schedule Specification

## Purpose
`forgectl schedule` runs the recurring jobs a machine's `config.toml` declares, from one launchd agent or systemd user timer, records how each run ended, and moves existing LaunchAgents and crontab entries into config.

## Requirements

### Requirement: Jobs are declared in config
Each `[[schedule.job]]` SHALL name a job (`name`: 1 to 40 of `a-z`, `0-9`, `-`, starting with a letter or digit, unique), a `command` argv array run without a shell, and exactly one of `every` (a duration such as `30m`, `12h`, `7d`; 5 minutes to 366 days) and `at` (`HH:MM`, or weekdays and a time such as `sun 03:00` or `mon,thu 09:30`, in local time).

#### Scenario: Weekly job
- **WHEN** a job sets `at = "sun 03:00"`
- **THEN** its next run is the coming Sunday at 03:00 local time

#### Scenario: Defaults
- **WHEN** a job sets neither `dir` (absolute or `~/`) nor `timeout_seconds`
- **THEN** it runs in the home directory with a limit of 3600 seconds

### Requirement: An invalid section runs nothing
A `[schedule]` section that does not validate, or that holds an unknown key, MUST make every `schedule` verb that reads the jobs exit 2 with an error naming the job or key, and MUST run nothing.

#### Scenario: Misspelled key
- **WHEN** a job sets `evry = "7d"` and `forgectl schedule tick` runs
- **THEN** it exits 2 naming the unknown key and starts no job

### Requirement: A config others can write runs nothing
`schedule tick`, `schedule run` and `schedule import --apply` MUST exit 2, running and changing nothing, when `config.toml` is not owned by the user or root, or is writable by group or other. `tick` and `run` MUST judge the file again just before each job. No forgectl command SHALL rewrite such a file while it declares a job, since the rewritten file is private and its jobs would then run.

#### Scenario: World-writable config
- **WHEN** `config.toml` declares a due job and has mode 0666
- **THEN** `schedule tick` exits 2 naming the file and its mode, and starts no job

#### Scenario: Init on a config others can write
- **WHEN** `config.toml` declares a job and has mode 0664, and `forgectl init` is run
- **THEN** it fails naming the file, and the file's bytes and mode are unchanged

### Requirement: Destructive jobs run dry until enabled
A job with `destructive = true` SHALL run with its `dry_run_flag` appended to its command until it also sets `enabled = true`. A destructive job with neither MUST be refused, as MUST `enabled` or `dry_run_flag` on a job that is not destructive.

#### Scenario: Not enabled yet
- **WHEN** a job has `command = ["prune", "~/notes"]`, `destructive = true` and `dry_run_flag = "--dry-run"`
- **THEN** its runs execute `prune ~/notes --dry-run` and `schedule list` shows its mode as `dry-run`

### Requirement: A dry-run flag must reach the program
A `dry_run_flag` MUST be refused on a command it could not reach: a shell's `-c` string, inline code for python, perl, ruby or node, or arguments after `--`. An option after the shell's or interpreter's script is the script's own and MUST NOT be refused as inline code.

#### Scenario: Flag cannot reach the program
- **WHEN** a destructive job's command is `["/bin/sh", "-c", "rm -rf x"]` with a `dry_run_flag`
- **THEN** the config is refused and nothing runs

#### Scenario: A script's own -c
- **WHEN** a destructive job's command is `["bash", "/opt/prune.sh", "-c", "conf"]` with a `dry_run_flag`
- **THEN** the config is accepted

### Requirement: Due jobs run once per slot
`forgectl schedule tick` SHALL run each due job, one at a time in config order. A job is due when the first slot after its last start has passed. Slots missed while the machine slept MUST produce one run, not one each. The first tick that sees a job, or a changed schedule on one, MUST record it and not run it. Each job's config MUST be read again just before it runs. `tick` SHALL exit 0 when it could do its work, whether or not a job failed, since the failure is recorded.

#### Scenario: Asleep through three slots
- **WHEN** a daily job's machine sleeps for three days and then wakes
- **THEN** the next tick runs the job once

#### Scenario: Switched back to dry runs during a tick
- **WHEN** `enabled` is removed from a destructive job while the tick runs an earlier job
- **THEN** that same tick runs the job with its `dry_run_flag`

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
`forgectl schedule run NAME` SHALL run the job now, in the mode its config gives, or as a dry run with `--dry-run`. It SHALL print the job's output, exit 0 when the job succeeds, 1 when it does not, and 2 for an unknown name or a `--dry-run` on a job with no `dry_run_flag`.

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
- **THEN** the row shows the argv that will run, including the appended flag

### Requirement: One agent per machine
`forgectl schedule install` SHALL install one agent that runs `schedule tick` every five minutes: a LaunchAgent on macOS, a systemd user timer on Linux. It MUST be safe to repeat, and MUST refuse a temporary `go run` build. `--dry-run` SHALL print what would be written and change nothing. `uninstall` SHALL unload and remove it and leave the jobs, state and logs. On any other system both MUST exit 2.

#### Scenario: Install twice
- **WHEN** `schedule install` runs again with nothing changed
- **THEN** it reports the agent is already installed and exits 0

### Requirement: Import existing jobs
`forgectl schedule import` SHALL list the user's LaunchAgents and crontab entries, each with an id and either the job it would become or the reason it cannot be imported. It MUST NOT change anything. `import ID` SHALL print the config block, and with `--apply` add it to `config.toml` and then remove the original, keeping a copy under forgectl's config directory. `--apply` MUST refuse, changing nothing, when the agent is not installed and loaded.

#### Scenario: Agent missing
- **WHEN** `schedule import com.example.prune --apply` runs with no agent installed
- **THEN** it exits 2, names `forgectl schedule install`, and leaves config and the LaunchAgent as they were

### Requirement: Import refuses what a job cannot express
An entry with a setting a job cannot express SHALL be listed as not importable, naming the setting and never its value, and `import ID` MUST refuse it. A difference in how or when an importable entry will run SHALL be shown as a note.

#### Scenario: Hourly at a set minute
- **WHEN** a crontab line runs at `15 * * * *`
- **THEN** it becomes `every = "1h"`, with a note that the clock times are not kept

#### Scenario: Plist with environment variables
- **WHEN** a LaunchAgent sets `EnvironmentVariables`
- **THEN** it is listed as not importable, naming that key and never its values
