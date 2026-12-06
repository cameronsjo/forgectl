## Why

The familiar mod opens a waiting question in Claude Code's question dialog by itself once the session is idle. In a worker's pane another agent types into, the next Enter it sends lands on that dialog and answers the question as the person. The mod cannot tell such a pane from a person's own, so the launcher has to say so.

Tracking: cameronsjo/cadence#2535.

## What Changes

- Every claude worker launch (the drain's and `surface launch --worktree`'s, which share `BuildInvocation`) sets `FAMILIAR_QUESTION_AUTO_OPEN=0` in the harness environment, after the profile's env, the same way it sets `FORGECTL_DRAIN_WORKER=1`.
- A person-facing launch and a codex or pi worker do not get it.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `launch`: claude worker environment turns off the familiar mod's question auto-open.

## Impact

- `internal/launch/invocation.go` (`buildEnv`, new `QuestionAutoOpenEnv`) and its test.
- Panes started by the cadence `herdr-orchestrator` skill go through `hc run`, not forgectl, so they are out of scope here.
