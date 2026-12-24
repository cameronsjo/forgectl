## Why

`forgectl menu` and the hub open with the project and branch, not with what waits on the operator. Root `--help` rows run to about 100 columns, so on a narrower terminal every long description breaks mid-word and restarts at column 0.

Tracking: cameronsjo/forgectl#1151. The first part (grouped root help, one-line menu rows, `init --dry-run`, the `status` verdict, the README quickstart) shipped earlier.

## What Changes

- The hub's status line, which `menu` also prints, leads with the desk when something waits there: `desk: 1 waiting → forgectl desk`, or `desk: 1 waiting, 2 asks → forgectl desk ui`.
- `menu --json` gains `header.desk` (`{"waiting"}`) and `header.asks` (`{"open"}`), each null when it was not read.
- On a terminal, root help wraps a command or flag description that would run past the edge, and lines the rest up under the description column.

The desk and its asks are the only sources. The sweep ledger is left out: it is a snapshot of unknown age, and the status line has no room to say how old it is. `forgectl attention list` still shows it.

## Capabilities

### Modified Capabilities

- `hub-menu`: what the status line holds and reads, the `menu --json` header, and how root help fits a terminal.

## Impact

- `internal/cli/hub_header.go`, `internal/cli/menu.go`, `internal/cli/execute.go`, `internal/tui/hub.go`, `docs/commands/menu.md`, `README.md`.
- It reads the desk through the read-only path `attention list` uses, and changes nothing in `internal/desk`.
