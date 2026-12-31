## Why

Nothing forgectl starts runs in tmux any more: reviews moved to herdr-core in cameronsjo/forgectl#1754, and the tmux launch adapter was already gone. What is left is a session jumper, a plugin, and the code that found reviews an older version started. Removing it leaves one host to test and support.

## What Changes

- **BREAKING** `forgectl tmux` is an unknown command and the `forgectl-tmux` plugin is no longer built. An old `forgectl-tmux` still on `PATH` keeps `forgectl tmux` working until it is deleted.
- **BREAKING** `surface launch --surface tmux`, and `--surface tmux` on a worker verb, are refused as an unknown surface name; the refusal names `hc` as the only surface.
- **BREAKING** `projects pick`, and a bare `projects`, print the chosen folder's path instead of opening a tmux session. The picker draws on stderr, and so does the candidate list without a terminal, so stdout is the path alone.
- **BREAKING** A review an older forgectl started in tmux can no longer be attached to, repaired or torn down. It lists as `?`, takes no slot, blocks nothing, and every verb that would remove it refuses and says how to finish it.
- **BREAKING** `menu --json` drops `header.tmux_sessions`, the hub's status line drops the tmux count, and `doctor` drops its `tmux` check.
- Saved worker rows that name tmux still decode and list as no longer supported.
- What forgectl knows about running inside tmux stays: the background-probe policy, program status through tmux's passthrough, and the pane variables that are stripped from launches and refused by `desk run`.

## Impact

- Surfaces: `tmux`, `surface launch --surface` and the worker verbs' `--surface`, `projects`, `projects pick`, `pr list|attach|teardown|cleanup|repair`, `menu --json`, `doctor`, the hub.
- Docs: `docs/commands/{pr,menu,doctor,projects-and-review}.md`, `docs/herdr.md`, `docs/hosts.md`, `README.md`, the bundled skill, ADR-0002, ADR-0005, ADR-0008.
- CI: the tmux install steps and the `tmux-escaped-rendering` job.
