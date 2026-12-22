# workflow — run declarative workflows composing forgectl's other verbs (alias: `flow`)

> Part of [forgectl](../../README.md) — see the [command roster](../../README.md#command-groups).

Which hosts show the status this command reports, and what each was measured to do: [../hosts.md](../hosts.md).

```bash
forgectl workflow run <name>              # run a workflow by name (alias: workflow r)
forgectl workflow run <name> --param k=v  # set a workflow param (repeatable)
forgectl workflow run <name> --dry-run    # print the resolved plan, run nothing
forgectl workflow run <name> --resume     # resume the last run from its first incomplete step
forgectl workflow status <name>           # show the last run's per-step checkpoint state (--json)
forgectl workflow list                    # list the built-in workflow names (--json)
forgectl workflow bless <name>            # approve a user workflow's exact bytes (Touch ID; macOS only)
forgectl workflow verify <name>           # check a workflow's blessing without running it (--json)
forgectl workflow trust init              # make this machine the trust anchor and first blesser (one-time)
forgectl workflow trust rebuild           # rebuild a lost or corrupt trust store from the installed anchor
forgectl workflow trust list              # show the anchor and the enrolled keys (--json)
```

`workflow` is the composition layer: a declarative TOML step list that forgectl parses, plans, and executes through the same seams the hand-run verbs use (git, launch, herdr-core). The design record is [ADR-0001](../adr/0001-workflow-dsl-toml-step-list.md) (the step list), [ADR-0002](../adr/0002-workflow-execution-model-and-verifier-seam.md) (the execution model), [ADR-0006](../adr/0006-workflow-blessing-user-presence-signing.md) (blessing), and [ADR-0007](../adr/0007-workflow-checkpoint-resume.md) (checkpoint and resume).

## Where workflows come from

A name resolves to `<config-dir>/workflows/<name>.workflow.toml` (macOS: `~/Library/Application Support/forgectl/workflows/`, Linux: `$XDG_CONFIG_HOME/forgectl/workflows/`, which defaults to `~/.config/forgectl/workflows/`), the same base as `config.toml`. When no user file of that name exists, a shipped built-in of the same name is used; a user file overrides a built-in. A name is a single plain name: one containing `/` or `\`, or `.` and `..`, is refused.

Built-in workflows are compiled into the binary and never need blessing. `clean-room-review` is the one built-in today.

## `run`

`workflow run <name>` loads the file, checks its blessing (user workflows only), parses it, resolves params, builds the plan, and runs each step in order. It prints `workflow "<name>" completed` on success (the `name` the file declares) and exits non-zero on any failure.

- **`--param k=v`** sets a param the workflow declares in its `[params]` table. Repeat it for more than one. A value without `=` or with an empty key is refused, as is a param the workflow does not declare, and a required param left unset. A param may not share a name with a step export (such as `${workspace}` or `${review}`).
- **`--dry-run`** prints the fully resolved plan and runs nothing. It skips the blessing check, because it is the review you do before deciding to bless a file, so it prints every step's fields in full, a `run` step's args included. A real run's logs and errors show a `run` step's args as flag names only. Keep credentials out of a workflow's args, and out of a dry run's captured output.
- **`--resume`** picks a failed run back up from its first incomplete step (see [Checkpoints and resume](#checkpoints-and-resume)). `--dry-run` and `--resume` cannot be combined.

A `run` step's stdout is drained and discarded, never captured, so a step may print any amount; a command that never stops printing is drained until it exits or the step's context ends.

Two runs of the same workflow cannot overlap: a run holds an advisory lock for its whole length, and a second concurrent run of that workflow fails at once instead of interleaving checkpoints. A dry run takes no lock.

While it runs, `workflow run` reports progress to the terminal over OSC 7501, so cmux and herdr show it (see [Program status](#program-status-osc-7501)).

## Checkpoints and resume

Every real run checkpoints each step as it completes, in a sidecar under `<config-dir>/workflows/.state/<name>.state.toml`. A fresh run (no `--resume`) clears the previous sidecar first, and a run that completes clears it too, so once a run ends the sidecar is left only by a failed or interrupted one.

`--resume` skips each leading step whose checkpoint is present and whose resolved inputs still match, and runs from the first one that does not. Once a step re-runs, every step after it re-runs too. A resume:

- checks the blessing again, like any run;
- refuses when there is no saved state (run it without `--resume` first);
- refuses when the workflow file has changed since the checkpointed run. The check covers the whole file, so any byte change invalidates every checkpoint;
- refuses when a step still to run needs an export (such as `${workspace}`) that only a skipped step produced. A step's outputs are not rebuilt from the sidecar, so such a workflow must be run fresh;
- prints `already complete — nothing to resume` and clears the state when every step is checkpointed.

## `status`

`workflow status <name>` reads the sidecar and shows the run id, start and update times, and each checkpointed step: what `--resume` would skip, as long as you resume with the same params (a step whose resolved inputs differ re-runs). With no saved state it says so (never run, or the last run completed cleanly). When the file has changed since that run, or its current definition cannot be loaded, it adds a note that `--resume` will refuse or is unavailable. It prompts for nothing and touches no trust state. `--json` prints `{"name","has_state","run_id","started_at","updated_at","steps":[{"index","uses","completed_at"}],"note"}`.

## `list`

`workflow list` prints the built-in workflow names, one per line. It does not list user workflows. `--json` prints `[{"name":...}]`.

## Blessing: `bless`, `verify`, `trust`

`workflow run` refuses a user workflow that is not blessed. Blessing signs the file's exact bytes, so one changed byte invalidates the signature. Re-bless after every edit; that is the point.

- **`workflow bless <name>`** signs the file behind a Touch ID (or account-password) presence prompt and writes a `<name>.workflow.toml.blessing` sidecar next to it. Before signing it refuses a built-in, a file that does not parse, a step whose verb this binary cannot run, and any `${...}` reference in a step's guarded fields (the fields that drive execution or enforce a control) other than an export from an earlier step. A param is set at run time, so it would change what you approved. It also refuses a param that shares a name with a step export. This machine's key must already be enrolled in the trust store.
- **`workflow verify <name>`** checks the blessing without running anything and exits non-zero when it is missing or invalid; use it as a preflight or in CI. A built-in reports as exempt. `--json` prints `{"name","builtin","valid"}` on success and nothing on stdout on failure.
- **`workflow trust init`** sets this machine up as the trust anchor and first blesser: it creates or reuses the machine's blessing key, signs a trust store enrolling it (one presence prompt) at `<config-dir>/trust.toml`, then installs the root-owned anchor at `/etc/forgectl/trust-anchor.pub` with `sudo`. The anchor is written last, so a cancelled `sudo` leaves the key and store in place. A re-run reuses the key, but it rebuilds, re-signs (another presence prompt) and rewrites the store before it installs the anchor. It refuses when an anchor already exists; rotation is a manual re-establishment.
- **`workflow trust rebuild`** rebuilds a deleted or corrupt trust store from the installed anchor, with no `sudo` and one presence prompt. Only the machine that holds the anchor key can run it, and the rebuilt store enrolls only that machine. It overwrites the store and refuses when the current valid store enrolls another machine.
- **`workflow trust list`** prints the anchor key id and each enrolled key (id, machine, date added). `--json` prints `{"anchor_key_id","keys":[{"key_id","machine","added_at"}]}`.

The signing key lives in the Secure Enclave, so **blessing is macOS-only**. The `forgectl-bless-helper` binary that performs it ships beside `forgectl` in the Homebrew cask, and forgectl finds it next to its own executable. Linux builds still verify blessings, because that path is pure Go, but cannot create them.

## Program status (OSC 7501)

`desk` (the dashboard and `desk watch`), `workflow run`, and the `workflow bless` and `workflow trust` ceremonies report their state to the terminal over the Program Status Protocol, so cmux's sidebar and herdr's status line show them the way they show an agent. Reports go to stderr, so `--json` and piped stdout stay clean, and each carries `id=forgectl:app=forgectl` (except in a herdr-core or herdr-app terminal, where it is the terminal's root record; see "Root record" below), so `clear` removes only forgectl's own row everywhere else. The dashboard's waiting row uses its own sibling id, `id=forgectl-desk`, so another forgectl command's `clear` is expected to leave it alone (inferred from the spec's record ids, not measured).

| Command | Reports |
|---|---|
| `workflow run` | `working` with `<name> <i>/<n> <verb>` and progress before each step (a resumed run shows `3/5`), `done` on success, `error` on any failure, or `error` reading `interrupted` on Ctrl-C or SIGTERM (forgectl still dies by the signal) |
| `desk` (the dashboard) | `blocked` with `kind=permission` and `<N> waiting` while any item waits for approval, cleared when none does and when the dashboard exits. Not sent when the herdr signal goes out (a herdr session with the herdr CLI found and `notify_herdr` on): there, the herdr notification and pane state described in [desk.md](desk.md) already signal it. In a herdr session where that signal is off, the row is sent. While a TTY item has the terminal it reports `working`, `<item> running`; a TTY item that exits non-zero is reported as `blocked` with no kind, `<item>: exit <rc> · log <path>` (never `error`), until the next TTY item starts or the dashboard exits; after each TTY item the dashboard re-asserts the row, with `clear` when there is nothing to report. Its own crash (a panic) is `error`, `desk stopped unexpectedly`. The row carries `id=forgectl-desk`, so a forgectl command run from a TTY item, which clears `id=forgectl`, is expected to leave it (not measured). See [desk.md](desk.md#program-status-osc-7501). A failed queue scan sends nothing, so while scans keep failing the last row stays, its count possibly stale. See the lifetime note below |
| `desk watch` | `blocked` with `kind=permission` while the item waits to start (pending, or claimed with no run yet), `working` with the step name once it runs, `done` on `RUN-END rc=0`, `error` on any other end, a lost or skipped item, or an interrupt. A `--deadline` expiry clears the row, because the run outlives the watch. `--responses` reports nothing |
| `workflow bless`, `trust init`, `trust rebuild` | `blocked` with `kind=auth` (a login or credential) and `Touch ID: <what>` while the presence prompt is open; `trust init` does the same for the `sudo` leg. The row is cleared when the call returns, on every path, and Ctrl-C or SIGTERM at the prompt leaves an `error` row reading `interrupted` |

- **Kinds:** a `blocked` report carries one of the protocol's three kinds. `permission` is an approval to do something (a waiting desk item), `question` is an answer the user must type, and `auth` is a login or credential. A host treats any other value as absent, so forgectl sends no `kind` for one.
- **Desk row lifetime:** the dashboard process holds its `blocked` row while it is open. `desk add` and the verbs that move an item out of pending run for a moment, and a host drops a `blocked` row when the reporting process exits, so a row set there would vanish at once. The dashboard is the one long-lived process that watches the queue: it sets the row when items wait, clears it when none do, and clears it when the dashboard quits or returns an error. A panic instead leaves `error`, `desk stopped unexpectedly`. Held and refused items are not counted.
- **Root record on herdr-core and herdr-app:** in a terminal with `HC_TERMINAL_ID` set and none of the `HERDR_*` variables (a herdr-core or herdr-app terminal), and not under tmux, screen or zellij, the reports carry no `id`, so they are the terminal's root record. herdr-core sets a terminal's `status` only from root reports (an `id`'d record is a child record and leaves `status` empty), and herdr-app shows only that status: measured on hc 0.1.21 and herdr-app 0.1.15, a plain terminal with a root `blocked` is listed in the Agents sidebar with a "Needs you" badge, `working` as a spinner and `done` as a hollow circle, while the same report with an `id` showed nothing. Two properties follow, both measured on hc 0.1.21. A root `clear` removes every record on the terminal, another program's `id`'d record included, so in this mode forgectl owns the terminal's whole status while it runs. And hc clears a terminal's status when its interactive shell returns to the foreground, so a root `done` does not outlive the command in a shell. Under tmux, screen or zellij the reporter keeps `id=forgectl`, because a tmux server copies `HC_TERMINAL_ID` into every pane, naming an outer terminal that all panes share and whose shell never returns to its prompt (screen and zellij panes are expected to inherit the variable the same way; that is inferred, not measured). A herdr-app terminal started from a herdr 0.9 pane inherits `HERDR_ENV` and keeps the `id`'d form. Everywhere else the report keeps `id=forgectl`, so it never clears another program's records.
- **Off switch:** set `FORGECTL_NO_PROGRAM_STATUS` to any non-empty value.
- **Off by itself** when stderr is not a terminal, `TERM=dumb`, or `FORGECTL_WORKER` or `FORGECTL_DRAIN_WORKER` is set. forgectl reads OSC 7501 from worker panes to decide readiness, so it never writes it inside one.
- **Off inside a desk item on a root-record host.** In a herdr-core or herdr-app terminal, a forgectl with `FORGECTL_DESK_ITEM` set (a command a desk TTY item runs) writes nothing: the terminal has one record and the dashboard holds it, and a failing command's `error` there read as forgectl itself having stopped. The dashboard reports the item instead. With an id'd record such a command reports as usual.
- **tmux:** reports are wrapped in tmux's passthrough, which needs `set -g allow-passthrough on`. Nested tmux is not handled.
- **A desk item that runs forgectl on a terminal** (through `script`) shares the dashboard's terminal. In a herdr-core or herdr-app terminal it writes nothing (see the rule above), and while the item has the terminal the dashboard reports `working`, `<item> running`. When the item ends the dashboard re-asserts its record: the item's outcome if it failed, the waiting count, or `clear`. On a host with id'd records the item's forgectl keeps its own `id=forgectl` record beside the dashboard's `id=forgectl-desk` row, and its `clear` is expected to leave that row alone (inferred from the spec's record ids, not measured).
- **A killed forgectl** (SIGKILL, a crash) leaves its last `working` row under tmux, since the terminal never sees the process exit. Clear it with `printf '\e]7501;state=clear:id=forgectl\e\\'` (a dashboard's row: `id=forgectl-desk`); in a herdr-core or herdr-app terminal, where the row is a root record, use `printf '\e]7501;state=clear\e\\'` (it clears every record on that terminal).
