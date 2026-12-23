# forgectl slot — one limit on heavy runs for the whole machine

> Part of [forgectl](../../README.md) — see the [command roster](../../README.md#command-groups).

```sh
forgectl slot run -- go test ./...                  # wait for a slot, then run
forgectl slot run --max 2 --wait 10m -- pnpm -r typecheck
forgectl slot ls                                    # who runs, who waits
forgectl slot ls --json                             # {"default_max": N, "running": [...], "waiting": [...]}
```

Each session can cap its own workers, but only the machine knows how many sessions are running suites. `forgectl slot run` puts every wrapped command in one line, so only a set number run at once. Unix only.

## How the line works

- A command starts when nobody is ahead of it and fewer than `--max` commands hold a slot. The line is strict: a caller with a higher `--max` does not pass one that is waiting.
- `--max` defaults to the number of performance cores on Apple silicon, and to the number of CPUs elsewhere. It counts commands, not their workers: a suite that starts 8 workers takes one slot.
- A caller that has to wait prints one line to stderr naming the caller just ahead of it, or the longest-running command when nobody is ahead. It prints one more line when it starts. A caller that gets a slot at once prints nothing.
- After `--wait` (default `30m`) it gives up, exits 75, and does not run the command. `--wait 0` takes a free slot or gives up.
- A `slot run` inside another uses the outer slot and does not wait, so a wrapped script may call another wrapped script. Everything inside it then shares that one slot, so wrap the workers or the whole run, not both. The outer run tells the inner one through `FORGECTL_SLOT`, which is ignored once that slot is free again.

## Exit codes

| Code | When |
| --- | --- |
| the command's own | it ran; 128 plus the signal number when a signal killed it |
| 2 | bad flag, no command, or a command that is not found |
| 75 | `--wait` ran out; the command did not run |
| 1 | the line could not be read or written, or the command could not be started; it did not run |

The command can return 1, 2 or 75 itself.

## Signals and crashes

`slot run` passes SIGTERM, SIGHUP, SIGINT and SIGQUIT on to the command and holds the slot until the command has ended. In the terminal's foreground, SIGINT and SIGQUIT are not passed on, because a typed Ctrl-C already reaches the command. A signal sent to the whole process group, as `timeout` does, reaches the command twice: once directly and once from `slot run`, which cannot tell who it was sent to.

Each caller locks a file of its own, and the kernel drops that lock when the process dies. The next caller then clears the file, so a crashed or killed `forgectl slot run` never keeps a slot or a place in the line.

Limits:

- If `slot run` itself is killed with SIGKILL, its command runs on, but its slot is free. For that time one command more than the limit can run.
- A command that hangs, or one suspended with Ctrl-Z, keeps its slot. Callers behind it give up after `--wait`.
- A waiting `slot run` suspended with Ctrl-Z keeps its place until 5 seconds after its own `--wait` ends. Then the others pass it, and it exits 75 if it resumes.
- A `slot run` suspended in the instant it updates the line makes the others exit 1 after 10 seconds, whatever their `--wait`.
- Processes a command leaves in the background do not count once the command has ended.
- There is one line per state directory, so another user, or a session with its own `HOME` or `XDG_STATE_HOME`, has its own. Do not delete the directory while something runs: the next caller starts a new line.
- There is no config key for the size yet.

## Files

`$XDG_STATE_HOME/forgectl/slots/` (else `~/.local/state/forgectl/slots/`), mode 0700. Each caller's file holds its program name, directory and start time. The command's arguments are never recorded, because they can hold a secret and other sessions print this.
