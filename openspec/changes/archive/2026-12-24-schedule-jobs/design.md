## Context

`resume hooks install` already installs a LaunchAgent, so rendering a plist and driving `launchctl` exist. This change makes them serve any chore and adds the systemd half.

## Decisions

- **A new `schedule` group.** `upgrade` updates forgectl itself and is run by hand. A job runner has its own state, logs and agent, and the issue already names `schedule list` and `schedule import`.
- **A missed run happens once, late.** A job is due when its next slot after its last start has passed, however long ago. Sleeping through three slots gives one run on wake. Skipping to the next slot would let a weekly job on a laptop that sleeps at 03:00 never run.
- **A new job waits for its first slot.** The first tick that sees a job records that time and runs nothing, so declaring or copying a config to a new machine fires no job. `schedule run` is the way to try one at once.
- **A changed schedule starts over the same way.** Slots of the new schedule that lie in the past were never missed, so an edit does not fire the job.
- **Config is read again before each run.** Waiting for the lock and for earlier jobs can take hours, and turning `enabled` off must work at once.
- **Jobs run one at a time, under one lock.** Chores do not contend with each other, and `schedule run` cannot overlap the agent. The cost is that a slow job delays the others, by at most its `timeout_seconds`.
- **The start is saved before the command runs.** A crash then leaves a run marked interrupted, not a job that starts again on every tick.
- **No shell.** `command` is an argv array. An imported crontab line is a shell string, so it becomes `["/bin/sh", "-c", line]`, visible as such.
- **A dry run is its own command.** `dry_run` is the whole argv to run instead of `command`. Appending a flag to `command` was tried and dropped: a shell's `-c`, inline code and `npm run` all swallow the flag, so the job deletes for real while saying it did not, and no list of such programs is complete. forgectl never edits a command.
- **Import refuses what it cannot carry over.** A plist key or cron field with no equivalent (environment, `KeepAlive`, a day of the month) makes the entry not importable, with the reason. It never drops one silently.
- **Import only reads.** An `--apply` that moved the entry was built and dropped. cron, launchd and forgectl differ in more ways than import can check: a user timer stops at logout without linger, and work left in the background is ended and still counts as ok. Each such difference broke a job that had been switched off elsewhere. So import prints the block and the notes, and the user switches the old entry off after seeing the new job run.
