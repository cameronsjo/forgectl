# Restore agent sessions after a restart or a closed space

A reboot, an hc core restart, or closing a herdr space by mistake ends the agent sessions (Claude Code, Codex, Pi, agy) running in it. Two things bring them back:

- **Undo a close** (herdr-app fork): a space or tab you close is held for 10 minutes with every agent still running. Undo puts it back as it was.
- **`forgectl resume restore`** (one command): after a reboot or core restart, reopens each lost session in its own conversation, in a space and tab named as before.

## How it works

```text
 harness writers                 hc core                      after a loss
 ---------------                 -------                      ------------
 Claude Code hooks  --+
 Codex hooks        --+-- forgectl resume mark --> labels on     forgectl resume restore
 Pi continuity ext. --+    (agent.kind,             the terminal  reads labels, builds argv
 agy status line    --+     agent.session,          (kept across  from a fixed table, opens
                            agent.state)             restarts)    tabs via herdr-app do
```

hc keeps a terminal's labels after the terminal is killed and across core restarts, so the labels are the only record; nothing else is stored.

## Prerequisites

- forgectl with `resume wire` and `resume restore` (`forgectl resume --help` lists both).
- The herdr-app fork build with held close (`herdr-app ls` output has a `held` key).
- pi-extensions main (continuity registers the restore mark) and dotfiles-core main (the agy status line marks).

## Set up a machine

1. Upgrade forgectl and apply dotfiles (this also syncs dotfiles-core):

   ```bash
   brew upgrade forgectl && chezmoi apply
   ```

2. Wire the Claude Code and Codex hooks. Idempotent; `update-all` re-runs it after every update:

   ```bash
   forgectl resume wire
   ```

3. Pull pi-extensions so Pi loads the restore mark, then run `/reload` in any open Pi session:

   ```bash
   git -C ~/Projects/pi-extensions pull --ff-only
   ```

4. Install the herdr-app fork build, then restart herdr-app (this ends every pane, so do it between sessions).

5. Check the machine. Every line must read `OK`:

   ```bash
   bash ~/Projects/cadence-ecosystem/forgectl/scripts/restore-setup-check.sh
   ```

   `restore --check` is green only once each harness you have open has marked its terminal (a turn or two after setup).

## After a reboot or core restart

```bash
forgectl resume restore            # pick, then restore
forgectl resume restore --dry-run  # see the plan, start nothing
```

The picker shows each session with its harness, cwd, exact argv, permission mode and age. Rows older than 24 hours, and shells that may have exited normally, start unselected. A second run right after a restore plans nothing.

## Undo a closed space or tab

Press `cmd-alt-t` (`ctrl-alt-shift-t` off macOS) within 10 minutes of the close. The sidebar footer shows `Held n · k agents` while anything is held. The hold time is `hold_close_s` (default 600, at most 1800). A scripted close (`confirmed: true`) is never held.

## What restore refuses

A row is shown with its reason and never started, even if you select it, when:

- the harness is unknown, or the session id is not a canonical lowercase UUID;
- the cwd is not an absolute, clean directory you own under `[resume] restore_roots` (default `$HOME`);
- for Claude Code, the session is still running, or `forgectl resume` resolves a different cwd for it.

## Troubleshooting

| Symptom | Check |
| --- | --- |
| A session is missing from the picker | `hc get <terminal>`: does it carry `agent.kind` and `agent.session`? If not, its writer is not wired (`restore-setup-check.sh`). |
| `claude+codex` check fails | `forgectl resume wire --dry-run` shows what is missing or stale. |
| `restore --check` reports a harness not wired | Open a session of that harness and give it one turn, then re-run the check. |
| Restore says another restore holds the lock | Another run is open (perhaps in its picker); finish it first. |

Audit trail: `forgectl resume restore --history`.

## Measured runs

<!-- Filled in from the done-check runs on each machine (plan Task 7). -->

- sjomba: not yet run.
- Work machine: not yet run.
