# What survives an hc core loss (2026-12-11)

Probe: `scripts/probe-hc-restart.sh` on a throwaway core (own `HC_SESSION`, `XDG_STATE_HOME`, `XDG_CONFIG_HOME`; refuses when the scratch core's pid is the live one, proved by `--self-test`). hc 0.1.23, sjomba. Four terminals: a kept `zsh -f`, a kept `pi`, a kept `zsh -f` killed with `hc kill` and labelled `restore.session=probe-123`, and an exited `true`.

## Results

| Path | Kept terminals | Finished terminals | Labels | Core id |
|---|---|---|---|---|
| `kill -9` of the core | still running the original program (the holder keeps them) | kept, same state and reason | kept | unchanged |
| `hc server stop` then `start` | same address, program replaced by `/bin/zsh -l` in the last cwd | kept | kept, on kept and finished terminals | unchanged |
| `SIGTERM` then `start` | same as stop/start | kept | kept | unchanged |

- Finished terminals and all their labels are persisted in `$XDG_STATE_HOME/herdr-core/<session>/terminals.json` and come back after every path. The live core's file holds 53 terminals, finished ones included.
- That file also stores each terminal's full environment (`restart_env`). Restore reads through `hc ls`/`hc get` only and never parses the file.
- Pi did **not** resume through OSC 7577 here: its kept terminal came back as `/bin/zsh -l` like the shell. The README's "pi does" is unconfirmed on this setup.
- The core id is stable across restarts of the same session, so it cannot mark "the previous core". A kept terminal whose `argv` changed to a login shell while it still carries harness labels is the reboot signal; a finished terminal with `reason` `killed` or `lost` is the close signal.
- A real reboot (holder killed too) is not probed here; stop/start and SIGTERM are the closest stand-ins. Task 7 checks a real reboot.

## Session ids

All four harnesses use a canonical lowercase UUID (8-4-4-4-12 hex):

| Harness | Example source | Resume argv that worked on 2026-12-11 |
|---|---|---|
| Claude Code | transcript file name, `transcript_path` label | `claude --resume <id>` |
| Codex | `~/.codex/sessions/**/rollout-*-<id>.jsonl`; hook payload `session_id` | `codex resume <id>` (from `--help`; not run) |
| Pi | `~/.pi/agent/sessions/<cwd>/<ts>_<id>.jsonl` | `pi --session <id>` |
| agy | status-line payload `session_id` = `conversation_id` | `agy --conversation=<id>` |

## Decision

hc labels are the restore store (plan Task 1 decision rule). Task 2 builds no forgectl restore store.

## Still open (moved to Task 3)

- Whether `HC_TERMINAL_ID` reaches agy's status-line child (it runs sandboxed) and Codex hooks.
- Whether herdr's Codex integration rewrites `~/.codex/hooks.json` on reinstall.
