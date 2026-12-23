## Why

Nothing says which surfaces can host a worker right now, or whether the calling shell is inside one. Callers write their own checks and get the hard parts wrong: a pane variable such as `HC_TERMINAL_ID` is inherited by child processes, so it does not prove where the caller runs, and `hc server status` starts a core when none is running.

Tracking: cameronsjo/forgectl#1437.

## What Changes

- New read-only `forgectl surface detect [--json]`. Per surface it reports whether the CLI is on `PATH`, whether the server runs, the running version and whether it hosts workers, whether the caller is verified inside it, the herdr-app space hc has the caller's terminal labeled for, and whether `surface launch` accepts it.
- It runs hc only after a connect shows a core listening.
- `surface launch` is unchanged: `--surface` is still required and nothing is picked for the caller.

## Capabilities

### Modified Capabilities

- `surface`: a new verb, `detect`.

## Impact

- `internal/cli/surface_detect.go`, `internal/surface/hcadapter/detect.go`, `docs/herdr.md`, `README.md`.
- It covers hc only, the one surface forgectl launches on. `surfaces` is a list so another can be added.
