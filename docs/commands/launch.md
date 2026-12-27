# forgectl launch — per-project Claude Code, Codex, Pi, and Antigravity CLI profiles

> Part of [forgectl](../../README.md) — see the [command roster](../../README.md#command-groups).

What works on which host, with the version each result was measured on: [../hosts.md](../hosts.md).

```sh
forgectl launch                    # drop straight into the resolved profile (no prompt)
forgectl launch <harness args…>    # apply the project profile, then exec the configured harness
forgectl launch agents --json      # pure passthrough (byte-clean); posture injected only when interactive
forgectl launch mcp list           # Claude subcommands, -- --help, --version: byte-clean, no posture
forgectl launch -p "<prompt>"      # print mode: only the profile's --permission-mode is injected
forgectl launch -- <harness args…> # `--` ends launch verbs: `-- doctor` is claude's, not forgectl's
forgectl launch --harness <name>  # override the resolved harness for this launch
forgectl launch --yolo [args…]     # elevate an interactive launch to full bypass
forgectl launch --here [args…]     # from a repo subfolder: start claude here, not at the repo root
forgectl launch which              # show the profile resolved for the current directory (alias: config)
forgectl launch init               # scaffold the [launch] section into config.toml
forgectl launch migrate            # explicitly import an existing claunch.conf without retiring it
forgectl launch init --from-claunch # deprecated alias for `launch migrate`
forgectl launch edit               # open config.toml in $EDITOR
forgectl launch doctor             # check harness availability + launch config validity
forgectl launch default set <field> <value>  # write one [launch.defaults] field (harness/model/effort/permission)
forgectl launch default set <harness> <field> <value>  # write a [launch.defaults.<harness>] field (per-harness model/effort/permission)
```

`forgectl launch` resolves a posture from the `[launch]` section of the same
`config.toml`, then **execs** Claude Code, Codex CLI, Pi, or Antigravity CLI (`agy`) in place (via
`syscall.Exec`, so Ctrl-C, the TTY, and the exit code pass through untouched).
There is no prompt — a bare `forgectl launch` drops straight into the resolved
profile. To resume or fork an earlier session, use `forgectl resume`, which
discovers sessions across every repo, flags the live ones, and restores their
tasks. Claude remains the compatibility default.

```toml
[launch.defaults]
harness         = "claude"   # or "codex" / "pi" / "agy"
model           = "opus"     # remove or replace for Codex/Pi/Agy
# effort        = "medium"   # low|medium|high|xhigh|max; unset = derived from model
permission_mode = "plan"     # Claude starts in plan; plan|default|manual|acceptEdits|auto|dontAsk|bypassPermissions, anything else is refused
allow_danger    = true       # adds --allow-dangerously-skip-permissions (reachable, not on)
# binary_path   = ""         # explicit claude path; $FORGECTL_CLAUDE_BIN overrides this
# Codex settings when harness = "codex":
# approval_policy   = "on-request"   # untrusted|on-request|never; older Codex accepted "untrusted", 0.160 refuses it
# sandbox           = "read-only"   # launch always starts non-writing; opt up to "workspace-write"
# codex_binary_path = ""      # $FORGECTL_CODEX_BIN overrides this
# Pi settings when harness = "pi":
# provider       = "lm-studio" # optional; unset = Pi's configured/default provider
# pi_binary_path = ""          # $FORGECTL_PI_BIN overrides this
# Antigravity CLI settings when harness = "agy":
# agy_binary_path = ""         # $FORGECTL_AGY_BIN overrides this

[[launch.project]]
match           = "~/Projects/minute"
model           = "sonnet"
effort          = "xhigh"    # omit to take sonnet's derived "high"
env             = { OTEL_EXPORTER = "otlp" }
add_dir         = ["~/Projects/minute/shared"]
```

Resolution expands `~`, picks the `[[launch.project]]` whose `match` is the **longest path-prefix** of the real working directory, and merges it over `[launch.defaults]` — scalars: project wins when set; `env`: merged, project wins on collisions; `add_dir`: concatenated and de-duplicated. No match falls back to defaults alone. Inspect the result with `forgectl launch which`.

A `match` written through a symlink resolves to its target when the symlink sits outside every git worktree, so a block for `~/src/foo` still applies after `~/src` becomes a link to `/Volumes/x/src`. A symlink inside a git worktree (a `.git` directory or file at or above the directory holding it) is never followed: content a repository can commit must not choose what a block covers. A block whose `match` goes through one does not apply. A warning names the symlink only when following it would have put the working directory under the block, or when the followed path cannot be resolved; a launch from anywhere else stays quiet. A `match` that cannot be resolved (it does not exist yet) is compared as written, with a warning. The working directory is always compared physically. This counts the directory that holds the symlink, so when `~` is itself a git worktree (a dotfiles repository checked out in your home), `~/src -> /Volumes/x/src` is refused too, and so is a symlink in the root of a meta-repository; write such a `match` with the real path (`/Volumes/x/src/foo`). `launch which` shows each block refused for the current directory in a `refused` row, and `--json` lists them as `refused_matches`, each with its `match`, `symlink` and `worktree` (or `error`, when the check for a worktree failed); the key is absent when there are none. Only git is detected: a symlink in a Mercurial, Jujutsu or Sapling repository with no `.git`, or in a home directory tracked by a bare git repository, is followed.

**Effort is the exception to "scalars merge like the others."** It resolves *last*, against the **final** model:

| Layer | Wins when |
|---|---|
| `effort` on the matching `[[launch.project]]` | set — beats everything below |
| `effort` in `[launch.defaults]` | set, and the project didn't set one |
| derived from the resolved model | neither layer set one |
| nothing — no `--effort` flag at all | the model is unmapped |

The derivation is `sonnet` → `high`, `opus`/`fable` → `medium`, with a `[1m]` context-window suffix (`opus[1m]`) treated as its base model. Anything else — `haiku`, `opusplan`, a full model id like `claude-opus-5` — emits **no flag**, leaving your `settings.json` `effortLevel` in charge. `opusplan` is excluded deliberately: it runs opus for planning and sonnet for execution, and those map to different levels.

Because derivation runs last, a project block overriding only `model` **re-derives** its level rather than inheriting one picked for a different model — unless `[launch.defaults] effort` is set, which is a deliberate global floor and survives the override.

A command-line `--model` does *not* re-derive: `forgectl launch --model sonnet` keeps the profile's effort, and last-flag-wins gives you sonnet at that level. Switch models mid-session with `/model` if you want the matching effort.

An `effort` outside the five accepted levels is rejected before anything is launched — by `forgectl launch`, `forgectl launch doctor`, and the `forgectl pr` review dispatch. That last one is why the check exists: a review runs in a *detached* terminal, where nobody is watching when the agent rejects a value and exits. `forgectl pr list` reports each session's state for exactly this reason — see the [pr](pr.md) section.

**Design invariants** (verified against `claude` v2.1.285):

- **Injected posture first, user args last** — a user-supplied flag (e.g. `--model`) overrides the profile because Claude Code is last-flag-wins.
- **`--add-dir` never sits directly before user args** — it is variadic, so
  the builder emits every `--add-dir` ahead of `--model`, which closes the
  list. Otherwise `forgectl launch "<prompt>"` would hand the prompt to claude
  as one more directory.
- **Claude subcommands, help, and version pass through byte-clean** — when the
  first argument is a Claude subcommand (`mcp`, `doctor`, `update`, …; also
  right after a leading `--`, since claude dispatches it there too) or is
  `-h`/`--help`/`-v`/`--version`, claude runs with no injected flags and no
  banner, as plain `claude` would, unless print mode is also selected
  (`launch -v -p hi` gets the print posture). The profile environment still
  applies. `forgectl launch --help` and `-h` are forgectl's own help; reach
  claude's with `forgectl launch -- --help`. Only
  the first argument counts: later, a help flag can be another flag's value
  (`-p --append-system-prompt --help "<task>"` runs the task), so it keeps the
  print or builder posture. The subcommand list is pinned against the
  installed `claude --help` by a test.
- **Print mode keeps only the permission mode** — when an argument before
  Claude's own `--` is `-p`/`--print` in flag position, or `--output-format`
  with stdout not a terminal (piped or redirected), forgectl injects the
  profile's `--permission-mode` first and nothing else: no model, effort,
  `--add-dir`, or `--allow-dangerously-skip-permissions`, and no banner. A
  later `--permission-mode` of your own still wins. On a terminal,
  `--output-format` without `-p` opens Claude's interactive session, so it
  keeps the builder posture, which also carries the permission mode. A print flag that is
  another option's value is not print mode: `--append-system-prompt -p
  "<task>"` keeps the builder posture. A flag forgectl does not know is
  assumed to take a value, which leaves the builder posture and its
  permission mode in place.
- **A piped run withholds `--allow-dangerously-skip-permissions`** — with
  stdout not a terminal, claude runs a prompt non-interactively even without
  `-p`, so `forgectl launch -- "<task>" | tee log` keeps the builder posture
  (permission mode, `--add-dir`, `--model`, `--effort`) but drops the one flag
  print mode drops for safety. The same holds for a bare `forgectl launch`
  (which keeps the session posture), `launch agents` with injection, and
  `forgectl resume`. `allow_danger` never makes bypass reachable in an
  unattended run. A flag you type into the arguments yourself still reaches
  claude.
- **`--no-danger` turns `allow_danger` off for one launch** — `forgectl
  launch --no-danger [args…]`, or `FORGECTL_LAUNCH_NO_DANGER=1` in the
  environment, drops `--allow-dangerously-skip-permissions` from every
  posture whatever `allow_danger` says, and prints one stderr note when it
  did. It only removes: with `allow_danger` off the argv is unchanged. It
  fails closed: the launch is refused when it would still reach
  `bypassPermissions`, because the profile's `permission_mode` is
  `bypassPermissions` or the arguments carry `--allow-dangerously-skip-permissions`,
  `--dangerously-skip-permissions`, or `--permission-mode bypassPermissions`.
  The variable reads `1`/`true`/`yes`/`on` as on and `0`/`false`/`no`/`off`
  or empty as off; any other value counts as on, with a warning. Like
  `--here`, the flag is forgectl's, counts only before `--` or the first
  harness argument, and never reaches the harness. `forgectl resume
  --no-danger` and `forgectl surface launch --no-danger` take the same switch
  and read the same variable; a `resume --keep-permission-mode` under it never
  carries `bypassPermissions`. A `settings.json` whose `defaultMode` is
  `bypassPermissions` is outside it.
- **One leading `--` belongs to forgectl, for every harness** — `forgectl
  launch -- <args>` skips launch's own verbs (`which`, `doctor`, `edit`, …) and
  drops the separator, so Claude, Codex, and Pi never see it. A shell wrapper
  that should behave like `claude` is `claude() { forgectl launch -- "$@"; }`.
- **`agents` is Claude-only** — Codex and Pi profiles reject the passthrough and
  point out that no adapter ships. Claude retains its agents-valid injection
  and byte-clean `--json`/`--help` passthrough. Those count only in flag
  position, not as a preceding option's value (`agents --settings --help`
  keeps its posture).
- **Claude and Codex start in postures that cannot write** — `permission_mode =
  "plan"` for Claude (print mode included; only subcommands, help, and version,
  which start no session, carry no permission mode), `sandbox = "read-only"`
  for Codex. Both are opt-ups:
  `allow_danger` makes bypass reachable, `sandbox = "workspace-write"` makes
  the checkout writable. Neither is on by default.
- **Pi uses Pi's native tool posture** — forgectl injects only configured
  `provider`/`model` selectors and the resolved profile environment. Configure
  Cadence bridge variables such as `CADENCE_BRIEFS_DIR`,
  `CADENCE_METRICS_DIR`, and `GIT_GUARDRAILS_ALLOWED_OWNERS` in `env`; forgectl
  passes their values to Pi but shows only their names in `launch which`.

**A claude session starts at the repository root when the settings live
there.** Claude Code reads `.claude/settings.json` and
`.claude/settings.local.json` only from the directory it starts in (measured on
2.1.292), so a session started in a subfolder of a repository silently runs
without the root's env, hooks, and permissions. `forgectl launch` and
`forgectl surface launch` therefore start claude at the repository root when
all of these hold:

- the directory has neither settings file of its own;
- walking up from it, the nearest directory with a `.git` entry (a directory,
  or the file a linked worktree has) holds one of them.

Otherwise claude starts where you are. The profile is still resolved for the
directory you ran from, so a `[[launch.project]]` block that matches the
subfolder still applies. The move prints one stderr line naming both
directories, and sets `PWD` to the root. It applies to the postures that start
a session (bare, builder, print, and `agents` with posture); the byte-clean
passthroughs (`mcp …`, `--help`, `agents --json`) never move, so `mcp add
--scope project` still writes where you ran it. Codex and Pi never move, since
neither reads `.claude`, and neither does a coordinator worker, which already
starts at its worktree's root.

Some other cases never move:

- **Continuing or resuming a session.** A launch whose arguments carry `-c`,
  `--continue`, `-r`, `--resume`, `--from-pr`, or `--teleport` (before
  claude's own `--`) stays put.
  Claude Code keeps sessions per project directory, so a move would silently
  resume the root's history, not the subfolder's.
- **Symlinked directories.** The walk follows the physical path, the same one
  profile matching uses. A `~/link` to `/real/pkg` looks for the repository
  above `/real/pkg`, never above `~`. A move starts claude at the physical root.
- **Your user configuration directory.** A root whose `.claude` is Claude
  Code's user configuration (`~/.claude`, or `$CLAUDE_CONFIG_DIR`) is never a
  settings root. Its `settings.json` is your user settings file, which applies
  everywhere already. Without this rule, a git-tracked home directory would pull
  every launch outside a repository up to `$HOME`.

**Relative paths resolve against the root after a move.** forgectl does not
rewrite path arguments, so a relative path in a flag or a prompt
(`forgectl launch -- "fix ./main.go"`) means the root's `./main.go`. Use an
absolute path, or `--here` to keep the session and its paths local.

`launch which` reports the move. A `runs in` row names the root when a bare
launch would start there. `run_directory` under `--json` names where the
session starts, and is present for the claude harness only. `surface launch
--dry-run` previews the same `run_directory` for a claude launch.

To stay put, pass `--here` as the **first** argument: `forgectl launch --here`,
`forgectl launch --here -- "<task>"`. Like the leading `--`, it is forgectl's
and never reaches the harness, and only the first position counts: `forgectl
launch -- --here` hands claude a `--here` of its own. `surface launch` takes it
as an ordinary flag, `--here`.

**Choosing the binary** uses env → config → PATH:
`FORGECTL_CLAUDE_BIN` / `binary_path` / `claude`, or
`FORGECTL_CODEX_BIN` / `codex_binary_path` / `codex`, or
`FORGECTL_PI_BIN` / `pi_binary_path` / `pi`, or
`FORGECTL_AGY_BIN` / `agy_binary_path` / `agy`. A declared harness uses its own
[`bin`](#other-agent-clis-launchharnessesname), then `PATH`.

A config key is refused when `config.toml` is owned by someone other than you or root, or is writable by group or other; the environment variable still wins, and a key you did not set is never refused over the file. A binary path read from the legacy `claunch.conf` is refused, and neither migration copies it into `config.toml`: the automatic migration leaves it in the backup (`claunch.conf.bak`, or a suffixed name when that already exists; the notice from the process that migrated prints the name), `launch migrate` leaves it in `claunch.conf`, and each names the key it left out. A process that finds `claunch.conf` already gone and every key it held already set in `config.toml` names the key too, but not the backup, which it did not write. Set it in `[launch.defaults]` in `config.toml`. The verdict comes from the file as it was read; ACLs are not read and the parent directory is not judged.

**On a network that requires a proxy**, set `[proxy] launch_profile` and
`launch`, `resume`, `surface launch`, and the `forgectl pr` reviewer all inject
that profile's variables into the harness environment — see [proxy](proxy.md),
which covers the two ways the `pr` path differs. A profile's `env` still wins
over the injected values.

**`launch which` names what gets injected.** An `injected` row (and
`injected_env_keys` under `--json`) lists the variable names forgectl adds on
top of the profile, with a `-` prefix on any it removes. Names only, never
values — the same rule the `env` row follows.

Codex modes translate to `codex`, `codex resume --last`, `codex fork --last`,
and `codex exec`. Clean-room reviews accept `--agent codex` only for
`forgectl pr local --operator-authored` — code you state that you wrote.

Pi launches as `pi [--provider <name>] [--model <pattern>]`, with operator
arguments appended last so an explicit command-line selector wins. Surface
placement stays separate: use `forgectl surface launch <target> --surface
hc`; forgectl does not add Pi-specific pane management or start,
probe, or supervise a local model server.

> **`--agent codex` requires you to assert authorship, by design.** The Claude
> clean room confines the reviewer to a deny-by-default allowlist with no
> command-execution primitive. Codex's `--sandbox read-only` scopes writes and
> network egress but not *which commands run*, so a prompt injection in a diff
> you did not write could reach a shell with read access to your whole home
> directory — and anything read reaches the model provider as tool output.
> `codex exec` exposes no way to confine that: it accepts no
> `--permission-profile`, and `shell_environment_policy.inherit=none` is
> honored by `codex sandbox` but ignored by `codex exec` (measured on
> codex-cli 0.146.0).
>
> So the boundary is drawn by **authorship**, not by sandbox and not by
> locality. A local path proves only that the *directory* is yours — `gh pr
> checkout` puts someone else's commit in your own repository, which is the
> ordinary way to review a PR. So `forgectl pr local --agent codex` refuses
> unless you pass `--operator-authored`, and `forgectl pr <ref>` refuses
> outright with no flag to override, since a fetched PR head is someone else's
> content by construction. Use `--agent claude` (the default) for anything you
> did not write.
>
> Refusal is enforced in the dispatch path before anything is fetched or
> created, and again at launch — the second check is what covers a session
> restored from a breadcrumb. Provenance is never inferred from a signal:
> not from HEAD being attached or detached, not from path or repository
> ownership, not from the Git author or a commit signature, and not from your
> profile, UID, or terminal.

Provenance is recorded in the session breadcrumb, which has one **downgrade
limitation** worth knowing: the breadcrumb decoder rejects unknown fields, so an
*older* forgectl refuses a breadcrumb written by a newer one. Upgrading is
seamless in the forward direction — legacy breadcrumbs read as unknown
provenance, so Claude, `pr list`, `pr attach`, and `pr teardown` keep working
and only Codex needs a fresh `--operator-authored` run. If you must roll back,
use the newer binary or recreate the session state; the field is never stripped
automatically, because doing so would silently change what the record asserts.

The decoder also requires a breadcrumb file to hold exactly one JSON record:
anything but whitespace after it is rejected, since forgectl writes one record
per file and trailing content means something else has written there. This
changes nothing for a file forgectl wrote — its own terminating newline is
whitespace — so there is no migration.

**Legacy `claunch.conf` migration** — on Darwin and Linux, a launch command captures the legacy file once, decodes that exact byte slice, and uses those same bytes for a no-clobber backup before retiring the named source. An existing `claunch.conf.bak` is never overwritten; forgectl allocates an exclusive `claunch.conf.bak.<random>` name instead. A hardlinked source is allowed, but retirement removes only the `claunch.conf` directory entry and leaves sibling links unchanged. When `config.toml` already has a `[launch]` table, the automatic migration merges the legacy additions into it and re-renders those tables, which drops comments and commented-out blocks inside them; before that rewrite it keeps the previous `config.toml` as `config.toml.bak` (or `config.toml.bak.<random>` when that exists, never overwriting it), and the notice names it. The rewrite also removes `[launch]` keys forgectl does not read, such as a misspelled `allow_dangr`; the warning on that run names each one and the backup that still holds it, and `launch doctor` fails on it. If that backup cannot be written, `config.toml` and the legacy file are left as they were. `launch migrate` is the explicit import-only form: it refuses an existing `[launch]` table and does not back up or retire the source.

Migration is refused outright when the captured file carries keys forgectl's launch schema has no field for. Such a file was only partly decoded, so rendering `[launch]` from that decode would drop the remainder and retirement would delete the one copy that still held it. Automatic migration reports the offending keys and leaves the source in place; `launch migrate` names them and exits non-zero. The read-only fallback stays lenient, so the fields forgectl does model still resolve a profile for that invocation. A `config.toml` sitting in the legacy directory is named as unmigratable rather than reported absent—it is probed for existence only, never opened, since forgectl migrates the historical `claunch.conf` format alone.

The path policy is lexical and fail-closed. An explicit `XDG_CONFIG_HOME` must be absolute, and both `<xdg>/forgectl/config.toml` and `<xdg>/claunch/claunch.conf` must be the exact cleaned children of that same root—prefix lookalikes and cross-root Darwin pairs are refused. With no explicit XDG value, Darwin keeps the historical native-config/`~/.config/claunch` pair. Symlinks, directories, FIFOs, sockets, devices, malformed TOML, unrepresentable keys, unstable reads, and identity drift are never migration sources. A legacy leaf symlink may still be followed only by the nonblocking read-only compatibility fallback when it resolves to a regular file.

On an automatic refusal, a missing native `[launch]` uses a safely decoded read-only legacy profile for that invocation; a present `[launch]`—even an empty table—remains authoritative. `FORGECTL_SKIP_LEGACY_MIGRATE=1` always selects that non-mutating behavior. No pre-capture refusal creates the config directory, writer lock, config temp, config file, or backup.

Config replacement, backup creation, and source retirement are separate reported phases. The config temp remains pinned by an attempt-owned descriptor: its name is identity-checked immediately before rename, and the renamed identity, exact bytes, and private mode are checked again before directory durability can be claimed. Cleanup immediately identity-validates the name and live descriptor before removal, preserving any replacement already visible at that check. The backup allocation likewise retains an attempt-owned identity descriptor through cleanup, so immediate inode reuse cannot make a replacement appear owned. The config file and its directory entry must be durable in the current attempt before backup begins; an added-zero retry reopens the current bytes, syncs the file, and syncs its parent before retirement can resume. If a config rename is visible but its identity/content/mode proof or directory sync fails, the source is retained. Any later backup or identity failure likewise retains the source; a failure syncing the legacy directory after unlink is reported as durability-unknown and keeps the verified backup.

A captured legacy name disappearing while a process waits for the writer lock is a successful peer no-op only when the locked `[launch]` config already supersedes every captured legacy addition. Otherwise the disappearance is reported as drift/refusal, the source is not claimed as cooperatively retired, and fallback uses the captured profile when no native `[launch]` is authoritative.

New config and backup files are owner-only and no broader than `0600`; a restrictive umask may narrow them further, and an existing config mode such as `0400`, `0200`, or `0000` is not broadened. Every cooperating launch/top-level init writer shares the same Unix sibling lock and atomic replacement path. Secure legacy mutation and directory-durability claims apply to Unix builds (the shipped Darwin/Linux targets); non-Unix builds refuse automatic and explicit legacy mutation before writer activity. Their developer-only normal init may make a replacement visible, but reports that directory durability and cross-process serialization are unavailable.

### Writing defaults: `launch default set`

`forgectl launch default set <field> <value>` writes one field of `[launch.defaults]` without opening an editor:

```
forgectl launch default set harness agy
forgectl launch default set model gpt-5-codex
forgectl launch default set effort high
forgectl launch default set permission acceptEdits
```

Without a harness, `field` is `harness`, `model`, `effort`, or `permission` (which writes `permission_mode`) and the value goes in the global `[launch.defaults]`. With a harness, it writes a `[launch.defaults.<harness>]` block so each harness carries its own `model`, `effort` and permission:

```
forgectl launch default set agy model gpt-5-codex
forgectl launch default set agy effort high
forgectl launch default set claude permission acceptEdits
```

A `[launch.defaults.<harness>]` block overrides the top-level `[launch.defaults]` scalars for the harness that launches — the default harness, a `[[launch.project]]` harness, or a `--harness` override — and loses to a matched project block. Per-harness `permission` is `permission_mode` for claude and agy, `approval_policy` for codex; pi manages its own posture, so only `model` is settable there. A config with no per-harness block resolves exactly as before.

The whole resolved posture is validated before the write with the same rules `launch doctor` uses, so an unknown effort level, a Claude model id under an `agy`/`codex` default, or an unknown permission mode is refused with exit code 2 and **nothing is written** — a per-harness value is validated in its own harness's context. The edit is line-based: comments, commented-out keys, and every other table (`[[launch.project]]`, `[launch.worker]`, declared harnesses) are left untouched; a new `[launch.defaults.<harness>]` block is appended after the `[launch.defaults]` keys. `config.toml` is per-machine, so by default a default set here changes only the machine it runs on.

**Syncing defaults across machines.** Set `[launch] defaults_source` to a path and `set` also writes the same `[launch.defaults]` / `[launch.defaults.<harness>]` block to that file (creating it and its parent if absent), so a chezmoi-managed copy can carry the shared defaults to your other machines:

```toml
[launch]
defaults_source = "~/.local/share/chezmoi/private_dot_config/forgectl/launch-defaults.toml"
defaults_sync   = true
```

With `defaults_sync = true`, `set` then commits just that one file and pushes it, so the change reaches the other machines with no further step. It stages and commits **only** the defaults file — never `git add -A`, never another path's staged change — and never force-pushes. A rejected or restricted push (the branch moved, or direct pushes to it are blocked) stops with a message and leaves the commit local for you to push. With `defaults_source` unset, nothing is mirrored and a set stays on this machine, as above.

### Worker posture: `[launch.worker]`

A coordinator worker (`forgectl surface launch --worktree`) does not take its posture from `[launch.defaults]`. Those are your interactive defaults, and their built-in `plan` would leave every worker unable to write. Each worker posture field comes from `[launch.worker]`, or the built-in worker value when it is unset. When the matched `[[launch.project]]` block sets the same field itself, the worker takes the stricter of the two:

```toml
[launch.worker]
permission_mode = "auto"          # claude workers; built-in value auto
sandbox         = "workspace-write" # codex workers; built-in value workspace-write
approval_policy = "on-request"    # codex workers; built-in value on-request
```

`forgectl launch which` shows what a worker started in the current directory gets: a `worker` row names each field, its value and its source (`default`, `launch.worker`, or `repo-profile`), and says when the worker floor would refuse it. `--json` carries the same as `worker`. `forgectl config` shows the posture with no project block matched.

**Following the launcher's mode: `--inherit-mode`.** `surface launch --worktree ... --inherit-mode <mode>` passes the launching Claude Code session's permission mode to a claude worker as a ceiling. The worker is never looser than the launcher, so a launcher in `plan` starts `plan` workers even when `[launch.worker] permission_mode = "auto"`. By default it never raises a worker: the value is the caller's claim, and nothing can check it, so a session claiming `auto` must not lift a worker above what the operator's config gives. To have workers follow the launcher up, opt in:

```toml
[launch.worker]
inherit_launcher_mode = true   # replaces an existing permission_mode line: a worker takes its mode from one or the other
```

Then a worker takes the launcher's mode, capped at `auto`: a coordinator in `auto` starts `auto` workers, and one in `bypassPermissions` or `dontAsk` still starts `auto` ones. The opt-in does nothing on its own: the coordinator must pass `--inherit-mode <its mode>` on every `surface launch --worktree` (in its launch command or wrapper), and a launch that omits it gets the built-in `auto` and prints a note saying so. Know what the opt-in grants: any caller that can run `forgectl surface launch` and passes `--inherit-mode auto` gets `auto` workers, including a worker launching its own sub-worker. That is no looser than `permission_mode = "auto"`, and the worker floor still caps it. Setting both `inherit_launcher_mode` and `permission_mode` refuses every worker launch, with an error naming both ways out; `launch which` and `forgectl config` show the conflict and the `permission_mode` value. `launch which` previews with no launcher mode, so under the opt-in it shows `auto` plus a note that a launch passing `--inherit-mode` gets that mode, up to `auto`. A stricter matched project block still wins. The preview names the source `launcher` when the flag set or capped the mode. Codex and pi workers ignore the flag, and the launch prints a note saying so.

Claude Code does not expose a session's live permission mode to the processes it starts: no environment variable carries it, the session's own argv shows only the starting mode, and the transcript's per-message `permissionMode` is an undocumented format. So the launcher states its mode; a coordinator in auto passes `--inherit-mode auto`.

To keep workers read-only, set `permission_mode = "plan"` in `[launch.worker]`; to run them unattended, set `"auto"`. When an explicit `[launch.defaults]` value is stricter than what a worker gets, the worker launch prints a note naming it.

**Trimming a claude worker: `settings`.** A worker loads everything an interactive session loads, except project `.mcp.json` servers you have not approved, which it starts with turned off so no approval dialog stops it ([What a claude worker loads](../herdr.md#what-a-claude-worker-loads)). To give it less, point `[launch.worker] settings` at a JSON file. forgectl merges it into the `--settings` document every claude worker already gets:

```toml
[launch.worker]
settings = "~/.config/forgectl/worker-settings.json"
```

```json
{
  "enabledPlugins": { "artificer-voice@workbench": false, "cadence-palette@workbench": false },
  "outputStyle": "default",
  "permissions": { "deny": ["Agent(cadence:doc-writer)", "Agent(cadence-voice:editorial-reviewer)"] }
}
```

The file can only take things away, so it cannot add a permission or a hook. It can still remove protections: turning off a guard plugin such as `cadence-guardrails` turns off its guards for the worker. It accepts four keys: `enabledPlugins` with `false` values (turns a plugin off for the worker, with its skills, agents, hooks, output style and MCP servers), `skillOverrides` with `off` only (Claude Code 2.1.305 applies it to user and synced skills, not plugin skills), `outputStyle`, and `permissions.deny` (an `Agent(plugin:agent)` rule also drops the agent from the worker's listing). Anything else refuses the launch: `permissions.allow`, `defaultMode`, `hooks`, `env`, a plugin set to `true`, a deny rule outside the `Tool`, `Tool(specifier)` or `mcp__…` shape, or a missing or unreadable file. A key forgectl sets keeps forgectl's value, and deny rules add to forgectl's. Codex and pi workers never read the file. `forgectl launch which` shows the file on a `settings:` line under the worker row (`worker.settings` under `--json`) and reports a file the launch would refuse.

**Trimming a claude worker: `tools`.** `[launch.worker] tools` gives claude workers only the built-in tools you list, passed as `--tools`. The tool listing is the largest block in a session's fixed context: on Claude Code 2.1.305, ten core tools in place of the cloud set of 38 saved about 18k first-request tokens.

```toml
[launch.worker]
tools = ["Bash", "Read", "Edit", "Write", "Grep", "Glob", "Skill", "Agent"]
```

Names are Claude Code's built-in tool names, case and all. Claude Code drops a name it does not know without a word, and `--tools read,bash` started a session with no tools at all, so forgectl refuses any entry that is not a capitalized name (`Read`, `WebFetch`). It does not check names against a list, because the built-in set differs between versions and machines; a misspelled capitalized name still drops silently. An empty list and `"default"` refuse the launch: leave the key out to keep every built-in tool. MCP tools are not built-ins and are not named here. A worker loses any tool you leave out, so a worker that fetches pages needs `WebFetch`, and one that waits on a process needs `Monitor`. Codex and pi workers ignore the list. `forgectl launch which` shows it on a `tools:` line under the worker row (`worker.tools` under `--json`).

**A worker that only reads: `--read-only`.** `forgectl surface launch . --surface hc --read-only --name watch --brief @watch.md` starts a claude worker with no worktree and no branch, for an agent that watches something and says whether it needs attention. It runs in the repository root, so what keeps it from writing is the tools it has:

- `--tools` is `Read`, `Grep` and `Glob`, or the part of that list `[launch.worker] tools` also names. There is no shell, no `Write` or `Edit`, and no `WebFetch` or `WebSearch`, whose arguments leave the machine.
- `--strict-mcp-config` and a `mcp__*` deny rule, because `--tools` does not cover MCP tools. The rule also covers the server of an open editor, which an interactive session can connect to by itself. forgectl turns that connection off too (`CLAUDE_CODE_AUTO_CONNECT_IDE=false`).
- `permission_mode` is at most `default`, whatever `[launch.worker]` says. The preview names that cap's source as `read-only`.

It therefore cannot fetch what it watches or run `surface send`. Give it the text with `--brief` or `surface brief`, or in a file it can read, and take its answer with `surface read --report`. `forgectl resume` refuses its session with exit 2, `--fork` and `--dry-run` included, and `resume restart` leaves it running: a resumed session takes its flags from your launch profile, so it would have every tool again, in your checkout, with the outside text already in its transcript. The launch records the session id in a file of its own beside the ledgers, so this holds after `surface close` too. Claude Code itself knows nothing of that record: `claude --resume` or `--continue`, run directly or through `forgectl launch`, still reopens the session with every tool, and a session the worker gets from `/clear` has a new id that is not recorded. From inside a linked worktree, the repository root is the main checkout, so that is what it reads. Where an enterprise `managed-mcp.json` is installed, Claude Code refuses `--strict-mcp-config` and the worker does not start.

Its hooks are still yours: a hook in your settings runs as it does in any session and can write. codex and pi are refused, because forgectl cannot take every tool that writes away from them. The ledger row carries `read_only`, which a forgectl from before this flag refuses to read, so upgrade every forgectl on the machine first. `list`, `read`, `ready`, `wait`, `brief`, `usage`, `close` and `forget` work on it. `surface status` exits 2, because it has no pull request.

`FORGECTL_LIVE_CLAUDE=1 go test ./internal/launch -run LiveReadOnly` checks the installed claude: a local stub API asks it to write through `Write`, `Bash` and an MCP tool that your settings allow, and no file may appear.

A pi worker takes none of the `[launch.worker]` fields: pi has no permission or sandbox flag, so it runs with pi's own config and extensions, as a claude worker runs with your settings (ADR-0010, 2026-10-08 amendment). It still takes no harness args, and `allow_danger` and `add_dir` are cleared.

A repo block can only make a worker stricter. Its `plan` wins over `acceptEdits`, and its `bypassPermissions` loses to it. A worker floor then caps every field at `auto`, `workspace-write` and `on-request`. Setting `dontAsk`, `bypassPermissions`, `danger-full-access` or `never` in `[launch.worker]` refuses the launch. `auto` is the built-in value (ADR-0010, 2026-12-18 amendment): a worker's tool calls go to Claude Code's classifier instead of a prompt, and its `--settings` carry `autoMode.classifyAllShell: true`, so every shell command does, even one your allow rules match. That key covers shell commands only: a non-shell allow rule (`WebFetch`, an `mcp__…` tool, a `Write` or `Edit` path) in your settings or the worktree's `.claude/settings.json` still approves its call without the classifier. Set `permission_mode = "acceptEdits"` in `[launch.worker]` to have shell commands off the allow lists wait at a prompt instead; a project block that sets `acceptEdits` or stricter also wins. The same values in a project block are not refused, but they lose to the stricter worker value. A value the tables do not rank is refused wherever a worker reads it: in `[launch.worker]`, and in a project block field for the worker's harness.

Antigravity CLI (`agy`) is built in: `permission_mode` maps to `--sandbox` with
`--mode plan`, `--mode accept-edits`, or `--mode auto`, `--sandbox` alone for
`default`/`manual`, and `--dangerously-skip-permissions` (without `--sandbox`)
for `bypassPermissions`. `dontAsk` and Claude shorthand model aliases (`opus`,
`sonnet`, `haiku`, `fable`, `opusplan`) are refused. Administrative subcommands
and `-h`/`--help`/`-v`/`--version` pass through byte-clean; print mode (`-p`,
`--print`, `--prompt`) passes only the mode flags and operator arguments.
Pass `--harness agy` to override a Claude default profile, and `--yolo` on any
interactive launch to elevate to full bypass (failing closed under `--no-danger`,
`FORGECTL_LAUNCH_NO_DANGER`, `allow_danger = false`, workers, or handoffs).

### Other agent CLIs: `[launch.harnesses.<name>]`

A harness forgectl has no adapter for is declared in `config.toml`, then selected like a built-in one: `harness = "<name>"` in `[launch.defaults]` or a `[[launch.project]]` block, or `surface launch --harness <name>`. For example:

```toml
[launch.harnesses.my-agent]
bin                     = "~/.local/bin/my-agent"   # absolute or ~/; unset = `my-agent` on $PATH
default_args            = []                        # first in every session's arguments
passthrough_subcommands = ["mcp", "plugin", "update"]
print_flags             = ["-p", "--print"]
model_args              = ["--model", "{value}"]
effort_args             = ["--effort", "{value}"]
add_dir_args            = ["--add-dir", "{value}"]

[launch.harnesses.my-agent.permission_modes]
plan              = ["--mode", "plan"]
acceptEdits       = ["--mode", "accept-edits"]
auto              = ["--mode", "auto"]
bypassPermissions = ["--dangerously-skip-permissions"]

[[launch.project]]
match           = "~/Projects/minute"
harness         = "my-agent"
permission_mode = "acceptEdits"
```

Check any declared CLI's flags against its `--help`.

- **Arguments, in order:** `default_args`, `add_dir_args` once per directory, the mode's arguments, `model_args`, `effort_args`, then yours. `{value}` is the profile's value; a field with no value or no template adds nothing. If the CLI's directory flag takes several values and nothing follows it, a prompt can be read as one more directory.
- **Permission modes use forgectl's names.** `permission_modes` maps `plan`, `default`, `manual`, `acceptEdits`, `auto`, `dontAsk` and `bypassPermissions` to the harness's own arguments. The profile default is `plan`. A mode with no entry refuses the launch, and `launch which` says so. For a CLI with no flag for a mode, write `plan = []`: it then starts in its own mode, and `which` lists `permission_mode` as not passed. `sandbox`, `approval_policy` and `provider` are for Codex and Pi, and a declared harness never gets them.
- **Bypass has to be asked for.** `allow_danger` adds nothing here. `--dangerously-skip-permissions`, its known spellings, and whatever `permission_modes.bypassPermissions` holds are refused anywhere else in the table. A profile selects them with `permission_mode = "bypassPermissions"`. `--no-danger` refuses that mode, and the same arguments typed by hand in the order they are declared. Declare another CLI's own spelling (`--yolo`) under that key, since forgectl cannot know it otherwise.
- **Effort is not derived** from the model; set `effort` to pass one.
- **Subcommands and print.** A first argument in `passthrough_subcommands`, or `--help`, `-h` or `--version`, runs with nothing added. A `print_flags` flag before `--` gets only `default_args` and the mode's arguments.
- **Trust.** The table chooses a program and its arguments, so a launch refuses it when `config.toml` is owned by someone other than you or root, or is writable by group or other, even with no `bin`, and forgectl will not rewrite such a file. There is no environment override for the binary.
- **Not available:** coordinator workers, `--brief` handoffs, and the Claude-only role options. `forgectl resume` always runs claude, with claude's default model in a directory whose profile names a declared harness.

`launch doctor` fails on every invalid table. A launch checks only the one it uses.

### Declarative role profiles: `[launch.roles.<name>]`

Role profiles replace ad-hoc launch wrapper scripts (such as `chief-of-staff.sh`) with a declarative `[launch.roles.<name>]` block selected by `forgectl launch --role <name>`, `forgectl launch which --role <name>`, or `forgectl surface launch --role <name>`:

```toml
[launch.roles.chief-of-staff]
charter_file = "~/Projects/cadence-ecosystem/scripts/chief-of-staff/charter.md"
disable_plugins = ["cadence-voice", "cadence-palette", "artificer-voice"]
posture = "autonomous"         # "autonomous" | "interactive"
exclude_claude_md = true       # excludes global CLAUDE.md, rules/**, and run-dir CLAUDE.md/AGENTS.md
session_name = "chief-of-staff"
```

- **Structured env contract:** every launch with `--role <name>` exports `FORGECTL_ROLE=<name>` and, when `posture` is set, `FORGECTL_POSTURE=<posture>` (`autonomous` or `interactive`).
- **Charter file:** `charter_file` (leading `~/` expanded, must be an absolute regular readable file) is passed to Claude Code via `--append-system-prompt-file`. Non-Claude harnesses refuse Claude-only role options cleanly.
- **Fail-closed guard-hook safety check:** `disable_plugins` matches plugin names (before `@marketplace`) against `$CLAUDE_CONFIG_DIR/plugins/installed_plugins.json` and turns them off via `--settings` (`enabledPlugins`). A plugin stays **on** (with a warning on stderr) unless its marketplace in `known_marketplaces.json` is remote (`github`, `git`, `url`) with no `source.path`, `marketplace.json` has a single entry for it with neither `hooks` nor `strict: false`, its `installPath` is absolute, and every hook in `hooks/hooks.json` and `.claude-plugin/plugin.json` is strictly on a non-blocking event (`SessionStart`, `SessionEnd`, `SubagentStart`, `Notification`, `PostModelSwitch`, `DirectoryAdded`, `WorktreeRemove`, `MessageDisplay`). Any unreadable, malformed, or non-regular file fails closed. To override explicitly, set `allow_unsafe_plugin_disable = true` in the role or pass `--allow-guarded-plugin-disable`.
- **Resuming & dry-run:** `forgectl launch --role <name> -- --resume <id>` preserves the role's charter, settings/exclusions, and posture env vars; `forgectl launch --role <name> --dry-run` prints the resolved invocation without starting the harness.

> Absorbed from the standalone `claunch` tool. A `claunch='forgectl launch'` shell alias preserves the old muscle memory.

## Local launch statistics

`forgectl` can count the harness launches it attempts, locally and only when you
ask it to. Collection is off unless `config.toml` says otherwise:

```toml
[launch]
usage_stats = true
```

Nothing but that key turns it on — no upgrade, migration, or environment
variable does, and a `usage_stats` in a legacy `claunch.conf` is ignored.

When on, one line is appended to
`${XDG_STATE_HOME:-~/.local/state}/forgectl/launch-usage.jsonl` immediately
before each harness exec forgectl attempts:

```json
{"schema_version":1,"ts":"2026-08-13T19:42:17Z","event":"exec_attempt","harness":"claude","model":"opus","session_mode":"new","posture":"default"}
```

`harness` is `custom` for one declared in `[launch.harnesses]`, never its name.

Those seven fields are the whole record. There is no directory, project,
repository, branch, session id, harness argument, prompt, environment variable,
task, host, user, or process id in it — and no hash of any of them. They are
still sensitive: exact timestamps describe when you work, a model label can name
an internal deployment, and the session and posture counts describe how you
work. Aggregating locally does not change that.

Nothing is uploaded. There is no network call, no device identifier, and no
import of the retired claunch wrapper's own log.

Read it back with `forgectl launch stats [days] [--json]`; `--json` emits an
aggregate only, while the JSONL file itself is your raw export. `forgectl launch
doctor` reports whether collection is on, where the file lives, and any
permission it had to tighten.

Rows are kept until you delete them. Setting `usage_stats = false` stops new
rows but neither hides nor removes old ones. Delete them yourself, while no
`forgectl launch`, `resume`, or `stats` is running:

```sh
rm -- "${XDG_STATE_HOME:-$HOME/.local/state}/forgectl/launch-usage.jsonl"
rm -- "${XDG_STATE_HOME:-$HOME/.local/state}/forgectl/launch-usage.jsonl.lock"
```

Deletion is permanent.

An `exec_attempt` means forgectl finished validating a profile and called
`exec`. It does not mean the harness started or that the session was useful:
nothing after `syscall.Exec` is observable from a process that replaced itself.
