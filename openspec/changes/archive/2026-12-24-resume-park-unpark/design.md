## Context

`resume restart` already proves a session is safe to stop: the pid is the claude that registered it, the status is exactly `idle`, the pane's foreground is that pid, and the input line is empty. Parking needs the same proof and two more things: that the session can be resumed later, and a record that it was parked.

## Decisions

### Idle signal

`idle` in Claude Code's registry already excludes a running turn or tool call (`busy`), an open prompt (`waiting`) and a background shell (`shell`), so no CPU sample is taken. `--idle` is measured from the newest of the transcript's last write, the registry's last update, and any subagent transcript's last write. A subagent transcript written in the last two minutes refuses the session with or without `--idle`, because the status of a session with a background subagent has not been measured.

### Refuse, do not wait

`restart` waits for a busy session. Park reports it and moves on: a busy session is not one to park.

### Both hosts

`restart` handles herdr 0.9 panes only. `unpark` opens herdr-app tabs, so park must handle those too, or a session could be parked once and never again. The terminal comes from `HC_TERMINAL_ID` in the claude process's environment, and `hc get` must report a foreground program that is that claude or one of its descendants. A nested claude inherits the variable, but the foreground is then its parent, so it is refused.

### Resumable means checked now

Before the signal, park runs every check `forgectl resume <id>` makes, and requires a transcript with at least one turn in the project folder Claude Code derives from the session's directory, which is where `claude --resume` looks.

### The parked list

One file per session under `parked/` in the snapshot store's directory, not a field in the snapshot record. Every Stop hook rewrites the records of live sessions, and one that started before the stop could overwrite the field. The file is written after the process has exited. A crash between the two leaves the session stopped and unmarked; `forgectl resume` still lists it.

A mark is dropped when its session runs again: by `unpark` once the session registers, or by the next snapshot that sees a process for it started after it was parked.

### Closing the pane

The pane is closed only when its own shell is back in the foreground and has no child process, so a dev server left in the background survives. Anything else leaves the pane open and says so. That is not a failure: the memory is already free.

### Pane placement on unpark

The selected herdr-app space, as batch resume does. The original tab was closed with its pane.

## Risks

- Text typed between the last screen read and the signal is lost, as with `restart`.
- Claude Code deletes old transcripts by its own retention setting, parked or not.
- hc's foreground field and herdr-app's `pane.close` are read from recorded fixtures, not from a live run.
