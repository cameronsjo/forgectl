## Decisions

- **Liveness is a flock, not a pid.** Each caller holds an exclusive flock on its own ticket for as long as it waits or runs. The kernel drops it at process death, so no pid, start time or age decides whether a caller is alive.
- **The slot belongs to `slot run`, not to the command's process tree.** Handing the locked descriptor to the command would keep the slot through a SIGKILL of `slot run`, but any daemon the command leaves behind would then hold it with no end. The cost is one command over the limit after such a SIGKILL.
- **A strict line.** A caller starts only when nobody is ahead, whatever its `--max`. Letting a higher `--max` pass would starve a lower one.
- **Callers poll every 250 ms** under a short-held lock, rather than block in flock(2), which promises no order and no deadline.
- **Arguments are not recorded.** They can hold secrets, and other sessions print the entries.
