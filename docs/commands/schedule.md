# forgectl schedule — recurring machine jobs

> Part of [forgectl](../../README.md) — see the [command roster](../../README.md#command-groups).

```sh
forgectl schedule list                    # each job: command, schedule, last run, exit code, next run
forgectl schedule run NAME                # run one now; --dry-run runs its dry_run command
forgectl schedule log NAME                # the end of what it printed (-n lines, default 100)
forgectl schedule install                 # install the one agent that runs due jobs; --dry-run prints it
forgectl schedule uninstall               # remove the agent; jobs, state and logs stay
forgectl schedule import                  # LaunchAgents and crontab entries, as jobs to declare; changes nothing
forgectl schedule tick                    # run what is due; the agent does this
```

Declare a chore in `config.toml` and forgectl runs it, instead of a script plus a LaunchAgent or crontab line for each. One agent per machine runs them all.

## Declaring a job

```toml
[[schedule.job]]
name = "prune-notes"
command = ["prune-notes", "/abs/notes", "--older-than", "14d"]
at = "sun 03:00"
destructive = true
dry_run = ["prune-notes", "/abs/notes", "--older-than", "14d", "--dry-run"]
# enabled = true          # delete for real, once the dry runs look right
```

| Key | Meaning |
| --- | --- |
| `name` | 1 to 40 of `a-z`, `0-9` and `-`. It names the log file too. |
| `command` | The argv, run with no shell. The program is a name on the agent's `PATH`, an absolute path, or starts with `~/`. Nothing else in it is expanded. |
| `every` | `30m`, `12h`, `7d`, `2w`: from 5 minutes to 366 days, counted from the last start. |
| `at` | `03:00`, or weekdays and a time: `sun 03:00`, `mon,thu 09:30`. Local time. If the clocks skip that time in spring, the job runs at the first time after the gap: `02:30` becomes 03:00 that day. Set exactly one of `every` and `at`. |
| `dir` | Working directory, absolute or starting with `~/`. Default: your home directory. |
| `env` | Optional table of environment variables (`env = { KEY = "VAL" }`) merged over the schedule agent's environment. Values are never displayed by `forgectl config`, and `[redacted-arg]` is refused. |
| `timeout_seconds` | How long one run may take. Default 3600, at most a day. |
| `destructive` | The job deletes things. Until `enabled = true`, its runs execute `dry_run` instead of `command`. |
| `dry_run` | The whole command to run while a destructive job is not enabled, under the same rules as `command`. It cannot equal `command`. forgectl runs it as written and cannot tell whether it deletes, so read a dry run's log before enabling the job. |
| `enabled` | Only for a destructive job. To stop any job, remove its block. |

A job with an unknown key or a bad value stops every job, not only that one, and `forgectl doctor` fails on it: a misspelled `destructive` must not turn a dry run into a real one.

`tick` and `run` refuse, with exit 2, to run jobs from a `config.toml` that someone else could have written: one that is not owned by you or root, or is writable by group or other. `doctor` fails on it. `forgectl init` and `launch init` will not rewrite such a file while it declares a job, because the rewrite makes it private and so trusted. Check that the jobs are yours, then run `chmod go-w` on the file.

Do not put a secret in `command` or `dry_run`: other processes can read an argv. `list` and `import` print an argument that looks like a credential as `[redacted-arg]`, but this is best effort: a password in a form forgectl does not know is printed as it is.

A `command` or `dry_run` that still holds `[redacted-arg]` is refused, so a block pasted from `import` cannot run until the real argument is back.

## When jobs run

- The agent looks every five minutes and runs the due jobs one at a time, in config order. A slow job delays the others, by at most its timeout.
- A run recorded while the clock was wrongly ahead counts as a run at the first tick after the clock is put right, so the next slot is counted from there.
- A slot missed while the machine was asleep or off gives **one** run when it is back, however many were missed.
- A job that is new to this machine, or whose schedule you changed, waits for its next slot. Use `schedule run` to try it sooner.
- Config is read again before each job runs, so an edit or a removal holds at once.
- `schedule run` counts as the last run, except a `--dry-run` of an enabled job. It waits if another job is running. It prints the output as `schedule log` does: a line at a time, control sequences escaped, a long line cut, and a line that looks like it holds a credential withheld. After a line over 1 MiB, the rest is only in the log.
- At `timeout_seconds`, or when forgectl is told to stop, the job's process group gets SIGTERM, and SIGKILL 10 seconds later. So does a background process the command leaves behind when it exits.
- A run cut short by a crash or power loss is recorded as `interrupted` and is not repeated before its next slot.

## The agent

`schedule install` writes `~/Library/LaunchAgents/local.forgectl.schedule.plist` on macOS, or `forgectl-schedule.service` and `forgectl-schedule.timer` under `~/.config/systemd/user` on Linux, and loads it. Run it once per machine, and again if forgectl moves. Changing jobs needs no new install.

Jobs get this `PATH`, not your shell's, also from `schedule run`: `~/.local/bin`, `~/bin`, `/opt/homebrew/bin`, `/usr/local/bin`, forgectl's own directory, then the system's. On Linux a user timer runs only while you are logged in, unless `loginctl enable-linger` is on.

On another Unix system, run `forgectl schedule tick` every few minutes from your own scheduler.

## State and logs

Both live in `schedule/` in forgectl's config directory: `state.json`, and `logs/<name>.log` (mode 0600). A run's output is cut at 10 MiB, and a log past 1 MiB is moved to `<name>.log.1` before the next run. On macOS the agent's own output goes to `agent.log`; on Linux, `journalctl --user -u forgectl-schedule`.

`forgectl doctor` has a `schedule` row: it fails when a job's last run failed, and warns when a job is more than 15 minutes late, no agent is loaded, or the loaded agent has never recorded a job although `config.toml` and the agent have not changed for 15 minutes. On a system where no agent can be installed, it does not ask for one: it warns of a late job, or of one no tick has recorded, and says to run `schedule tick` from your own scheduler.

## Importing existing jobs

`schedule import` lists your own LaunchAgents and crontab entries, each with an id and either the job it would become or why it cannot be one. `import ID` prints the config block and its notes; `--name` picks another job name. It changes nothing. To move an entry:

1. Paste the block at the end of `config.toml`, and run `schedule install` if no agent is loaded.
2. Wait for the job's first run and check it with `schedule list` and `schedule log NAME`. Until step 3 the old entry runs too, so if running twice does harm, switch the old one off first and try the new one with `schedule run NAME`.
3. Switch the old entry off, as `import ID` says: delete its line with `crontab -e`, or unload the LaunchAgent with `launchctl bootout` and move its plist out of `~/Library/LaunchAgents`.

The notes name the differences forgectl knows of. cron and launchd differ from it in others too, so check the first run.

- On Linux, cron runs a job whether or not you are logged in, but forgectl's user timer stops at logout unless linger is on. Turn it on with `loginctl enable-linger`. The note says whether it is on now.
- A process the command leaves in the background (`work &`) is ended when the command exits, and the run can still count as `ok`. Make the command wait for its work.
- An argument that looks like a credential is printed as `[redacted-arg]`. Put the real one back when you paste: until then the config is invalid and no job runs. Check the block for passwords before you share it, since hiding them is best effort.
- An entry with something a job cannot express is refused, not trimmed: non-`PATH`/`HOME` `EnvironmentVariables`, `KeepAlive`, `WatchPaths`, a day of the month, a `%` in a cron command, or a crontab line below a variable setting. A LaunchAgent whose `EnvironmentVariables` only sets `PATH` or `HOME` is importable with a note that the job runs under the schedule agent's `PATH` and `HOME`; declare `env = { KEY = "VAL" }` on the job when custom variables are needed.
- A cron command becomes `["/bin/sh", "-c", "<line>"]`.
- The block sets `timeout_seconds = 86400`, the longest limit, since the original had none.
- An hourly or stepped entry becomes `every`, which counts from the last start and does not keep the clock times.
- Symlinked plists are refused, since another tool manages them.
- The job runs for real. If it deletes things, consider `destructive`, with `dry_run` set to the whole command to run instead.

## JSON

`list --json` prints `{"agent": {"kind", "installed", "loaded", "path"}, "jobs": [...]}`. Each job has `name`, `schedule`, `command`, `dir`, `mode` (`live` or `dry-run`), `last_start`, `last_end`, `last_mode`, `trigger` (`schedule` or `manual`), `outcome` (`""`, `running`, `ok`, `failed`, `timeout`, `interrupted`), `exit`, `next`, `overdue` and `log`. Times are UTC. `exit` is null when the command did not exit by itself.

`import --json` prints `{"entries": [{"id", "source", "importable", "reason", "name", "schedule", "command", "notes", "block", "switch_off"}], "notes"}`. `block` is the config text and `switch_off` says how to stop the original; both are empty for an entry that cannot be imported.

## Exit codes

| Code | When |
| --- | --- |
| 0 | It worked. For `tick`, also when a job failed: the failure is recorded. |
| 1 | `run`: the job failed. Otherwise, the work could not be done. |
| 2 | Nothing was done: a bad call, an unknown job, an invalid `[schedule]`, a `config.toml` others can write, or no agent support on this system. |
