## Why

Reviews are the last thing `forgectl` starts in tmux. Running them on herdr-core puts them where every other launch already is, keeps a finished review's output readable, and lets tmux support be removed later. Follows cameronsjo/forgectl#1753.

## What Changes

- **BREAKING** `pr <ref>`, `pr local` and `pr pick` start reviews in herdr-core (`hc`) terminals and need `hc` on `PATH`. They no longer need or use tmux.
- `pr attach` runs `hc attach` in the current terminal, and `pr open` opens its shell in an hc terminal. Both need a terminal. On a finished review `pr attach` prints the review's text instead, and needs none.
- A finished review takes no slot, shows as `finished`, and is ended by `pr teardown`, even when its workspace is gone.
- `pr list` gains field 7 (`note` in `--json`), field 8 (`address`) and the statuses `finished` and `terminal gone`. One review that cannot be read shows `?` and no longer hides the others.
- A review an older forgectl started in tmux still lists, marked `started by an older forgectl`, and can be attached to, repaired and torn down.
- The human `pr repair` report says `review live` and `not running` instead of `window live` and `no window`.
- An older forgectl cannot read a session record this version writes.

- A review gets the calling shell's environment, without what describes the launching session or points git at another repository. The Claude reviewer keeps model provider and login variables.
- `surface launch` and every hc call stop passing on `OSC7577_TOKEN`; `desk run` refuses while it is set, as it does for hc's other per-terminal variables.

## Impact

- `internal/pr`, `internal/cli` (`pr*`, `status`, `hub_header`, `launch_env`), `internal/surface` (service, `hcadapter`, `backend`).
- `docs/commands/pr.md`, `docs/commands/proxy.md`, `docs/commands/launch.md`, `docs/configuration.md`, `README.md`.
