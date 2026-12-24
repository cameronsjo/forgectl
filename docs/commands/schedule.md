# forgectl schedule — recurring machine jobs

> Part of [forgectl](../../README.md) — see the [command roster](../../README.md#command-groups).

```sh
forgectl schedule list                    # each job: command, schedule, last run, exit code, next run
forgectl schedule run NAME                # run one now; --dry-run runs it with its dry_run_flag
forgectl schedule log NAME                # the end of what it printed (-n lines, default 100)
forgectl schedule install                 # install the one agent that runs due jobs; --dry-run prints it
forgectl schedule uninstall               # remove the agent; jobs, state and logs stay
forgectl schedule import                  # LaunchAgents and crontab entries that could move here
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
dry_run_flag = "--dry-run"
# enabled = true          # delete for real, once the dry runs look right
```

| Key | Meaning |
| --- | --- |
| `name` | 1 to 40 of `a-z`, `0-9` and `-`. It names the log file too. |
| `command` | The argv, run with no shell. The program is a name on the agent's `PATH`, an absolute path, or starts with `~/`. Nothing else in it is expanded. |
| `every` | `30m`, `12h`, `7d`, `2w`: from 5 minutes to 366 days, counted from the last start. |
| `at` | `03:00`, or weekdays and a time: `sun 03:00`, `mon,thu 09:30`. Local time. Set exactly one of `every` and `at`. |
| `dir` | Working directory, absolute or starting with `~/`. Default: your home directory. |
| `timeout_seconds` | How long one run may take. Default 3600, at most a day. |
| `destructive` | The job deletes things. It runs with `dry_run_flag` added at the end of `command` until `enabled = true`. |
| `dry_run_flag` | The program's own dry-run flag. forgectl trusts it, so read a dry run's log before enabling the job. |
| `enabled` | Only for a destructive job. To stop any job, remove its block. |

A job with an unknown key or a bad value stops every job, not only that one, and `forgectl doctor` fails on it: a misspelled `destructive` must not turn a dry run into a real one. A `dry_run_flag` is refused where it would not reach the program: after a `--`, behind a shell's `-c` or `env -S`, or after inline code for python, perl, ruby or node (`python3 -c`, `perl -e`). Put such a script in a file.

`tick` and `run` refuse, with exit 2, to run jobs from a `config.toml` that someone else could have written: one that is not owned by you or root, or is writable by group or other. `import --apply` refuses it too, and `doctor` fails on it. `forgectl init`, `launch init` and the `claunch.conf` migration will not rewrite such a file while it declares a job, because the rewrite makes it private and so trusted. Check that the jobs are yours, then run `chmod go-w` on the file.

Do not put a secret in `command`: other processes can read an argv. `list` withholds an argument that looks like a credential.

## When jobs run

- The agent looks every five minutes and runs the due jobs one at a time, in config order. A slow job delays the others, by at most its timeout.
- A run recorded while the clock was wrongly ahead counts as a run at the first tick after the clock is put right, so the next slot is counted from there.
- A slot missed while the machine was asleep or off gives **one** run when it is back, however many were missed.
- A job that is new to this machine, or whose schedule you changed, waits for its next slot. Use `schedule run` to try it sooner.
- Config is read again before each job runs, so an edit or a removal holds at once.
- `schedule run` counts as the last run, except a `--dry-run` of an enabled job. It waits if another job is running.
- At `timeout_seconds`, or when forgectl is told to stop, the job's process group gets SIGTERM, and SIGKILL 10 seconds later. So does a background process the command leaves behind when it exits.
- A run cut short by a crash or power loss is recorded as `interrupted` and is not repeated before its next slot.

## The agent

`schedule install` writes `~/Library/LaunchAgents/local.forgectl.schedule.plist` on macOS, or `forgectl-schedule.service` and `forgectl-schedule.timer` under `~/.config/systemd/user` on Linux, and loads it. Run it once per machine, and again if forgectl moves. Changing jobs needs no new install.

Jobs get this `PATH`, not your shell's, also from `schedule run`: `~/.local/bin`, `~/bin`, `/opt/homebrew/bin`, `/usr/local/bin`, forgectl's own directory, then the system's. On Linux a user timer runs only while you are logged in, unless `loginctl enable-linger` is on.

On another Unix system, run `forgectl schedule tick` every few minutes from your own scheduler.

## State and logs

Both live in `schedule/` in forgectl's config directory: `state.json`, and `logs/<name>.log` (mode 0600). A run's output is cut at 10 MiB, and a log past 1 MiB is moved to `<name>.log.1` before the next run. On macOS the agent's own output goes to `agent.log`; on Linux, `journalctl --user -u forgectl-schedule`.

`forgectl doctor` has a `schedule` row: it fails when a job's last run failed, and warns when a job is more than 15 minutes late or no agent is loaded.

## Importing existing jobs

`schedule import` lists your own LaunchAgents and crontab entries, each with an id and either the job it would become or why it cannot be one. `import ID` prints the config block. `import ID --apply` adds the block to `config.toml` and then removes the original, keeping a copy of the plist (or the whole crontab) in `schedule/imported/`. `--name` picks another job name.

- `--apply` needs the agent installed and loaded, or the job would stop running.
- An entry with something a job cannot express is refused, not trimmed: `EnvironmentVariables`, `KeepAlive`, `WatchPaths`, a day of the month, a `%` in a cron command, or a crontab line below a variable setting.
- A cron command becomes `["/bin/sh", "-c", "<line>"]`.
- The block sets `timeout_seconds = 86400`, the longest limit, since the original had none.
- An hourly or stepped entry becomes `every`, which counts from the last start and does not keep the clock times. `import` notes this and other differences, such as a LaunchAgent that is not loaded today.
- Symlinked plists are refused, since another tool manages them.
- An imported job runs for real. If it deletes things, consider `destructive` and `dry_run_flag`. A cron import cannot take a `dry_run_flag` as it is: behind `/bin/sh -c` the flag is refused, and that stops every job. First move the command into a script file and make that file the job's `command`.

To undo an import, remove the job's block, copy the plist back and load it with `launchctl bootstrap gui/$(id -u) <plist>`, or run `crontab <copy>`.

## JSON

`list --json` prints `{"agent": {"kind", "installed", "loaded", "path"}, "jobs": [...]}`. Each job has `name`, `schedule`, `command`, `dir`, `mode` (`live` or `dry-run`), `last_start`, `last_end`, `last_mode`, `trigger` (`schedule` or `manual`), `outcome` (`""`, `running`, `ok`, `failed`, `timeout`, `interrupted`), `exit`, `next`, `overdue` and `log`. Times are UTC. `exit` is null when the command did not exit by itself.

`import --json` prints `{"entries": [{"id", "source", "importable", "reason", "name", "schedule", "command", "notes"}], "notes", "applied", "backup"}`.

## Exit codes

| Code | When |
| --- | --- |
| 0 | It worked. For `tick`, also when a job failed: the failure is recorded. |
| 1 | `run`: the job failed. `import --apply`: the job was declared but the original is still there. Otherwise, the work could not be done. |
| 2 | Nothing was done: a bad call, an unknown job, an invalid `[schedule]`, a `config.toml` others can write, no agent for `--apply`, or no agent support on this system. |
