# forgectl configuration

> Part of [forgectl](../README.md) — see the [command roster](../README.md#command-groups).

Optional. forgectl runs with sensible defaults and no config file. To persist preferences, drop a TOML file at `config.toml` in your OS config dir:

- macOS: `~/Library/Application Support/forgectl/config.toml`
- Linux: `~/.config/forgectl/config.toml`

A `config.toml` that exists but does not parse is an error, not a fallback to defaults: every command exits `2` and names the file, line and column. So is one that exists but can't be read, such as a file you lack permission to read, a directory, or a FIFO: the error names the file and the reason. Only an absent file selects the defaults. `forgectl config` (alias `cfg`), `doctor`, `launch edit` and `launch doctor`, plus help, version and completion, still run so you can find and fix the file. So does `resume snapshot`, which runs from a Stop hook and always exits 0. `init` does not: it refuses to rewrite a file it cannot parse.

User workflow files share the same base: `<config dir>/workflows/<name>.workflow.toml`.

`forgectl surface ready` can take its readiness predicates from `<config dir>/surface-ready.toml`. Without that file it uses the table built into the binary (`internal/herdr/ready/predicates.toml`). A file that exists replaces the built-in table whole, so start from a copy of it. It must be a regular file (not a symlink), not writable by group or others, and at most 64 KiB; anything else, or a file that does not parse, is an error rather than a fallback. Predicates are never read from a repo or worktree.

```toml
no_icons  = false   # use ASCII markers instead of Nerd Font glyphs
log_level = "off"   # off | debug | info | warn | error
log_file  = ""      # "" = auto (daily-rotated file); "-" = stderr; or an explicit path
```

`forgectl config` (alias `cfg`) prints **every** section of the config — the host scalars, `[launch]` and its `[launch.defaults]`, and every domain section down to the nested `[review.gitea]` — one dotted key per line, each marked `(set)` when the config file supplied it or `(default)` when it came from a built-in fallback.

That marker is the point. Every section's zero value means "absent, built-in defaults apply", so a value alone cannot tell a key you never set from a key you misspelled. The command also lists **unrecognized keys** — anything in the file that bound to no field, which catches `probe_hostt` and a key filed under the wrong section — and surfaces the decode error from a malformed file instead of silently defaulting past it. Resolved values that differ from the stored ones (the `off` log level, the dated log path, the launch binary chosen by `FORGECTL_CLAUDE_BIN` > `binary_path` > `PATH`) print in their own labeled blocks. The `[launch] resolved` block shows the profile `forgectl launch` would use. When `config.toml` has no `[launch]` section and a legacy `claunch.conf` has not been migrated, that is the legacy profile, and the block names its file; the entries above still show what `config.toml` says. `--json` carries the source as `launch_resolved.config_path` and `launch_resolved.config_note` (`legacy`, or empty for a `[launch]` section), the pair `launch which --json` reports. When `config.toml` has a `[launch]` section and the next launch would merge settings from `claunch.conf` into it, the block shows the merged profile and the note says a merge is pending. `config` reads the legacy file and never migrates it.

The settings an environment variable can supply print in one more block, as the verbs that read them resolve them, each with its source: `sessions.dsn` (`FORGECTL_SESSIONS_DSN` over the file; the value stays `(redacted)`), `bench.hearth_dir` and `bench.chronicle_dir` (the file over `HEARTH_DIR` and `CHRONICLE_DIR`), and `desk.dir` (`DESK_DIR`, `CLAUDE_DESK_DIR`, `XDG_STATE_HOME`, else `~/.local/state/forgectl/desk`). The source is the variable's name, `config`, `default`, `unset`, or `error` with the reason as the value (a relative `DESK_DIR`, say). `--json` carries it as `env_resolved: [{key, value, source}]`. The entries above still show what the file says, so with only `HEARTH_DIR` set, `bench.hearth_dir` reads `""` (default) there and the variable's value here.

`sessions.dsn` renders as `(redacted)`; its `(set)`/`(default)` marker is the useful signal and a connection string can carry a password. `launch.defaults.env` and `proxy.profiles` render their **key names only** for the same reason — they hold arbitrary environment values or credential-bearing proxy URLs. `forgectl launch which` applies the same policy to the launch map. `proxy.launch_profile` is a profile **name**, not a value, so it renders plain while the profile it names stays redacted.

Proxy values reach exactly two forgectl outputs, both purpose-built and neither a display surface: the `proxy use` shell protocol, and the environment of a harness started with `proxy.launch_profile` set — both described in the [proxy](commands/proxy.md) doc. Capture the shell protocol through the wrapper rather than displaying it. Note what the second one implies: a launched agent can read its own environment, so every proxy value is readable by the harness and anything it runs. A `forgectl pr` review receives the same values, so a launch profile whose proxy URL carries `user:pass@` is refused.

`--json` emits the same information machine-readably and is the stable surface — the human rendering may reflow.

## Logging

Logging is **off by default**. Set `log_level` to `debug` for the full narrative (every subprocess, with timing) or `info` for just the success/failure story. Logs follow an action-oriented pattern — `Preparing to…` / `Successfully…` / `Failed to…` — so they read top-to-bottom when something goes sideways.

With `log_file = ""` (the default target once a level is set), forgectl writes to a daily file — `forgectl-YYYY-MM-DD.log` — in the config dir and prunes any such file older than 7 days on startup. Set `log_file = "-"` to log to stderr instead, or give an explicit path to opt out of rotation.

## Per-command config sections

Several command groups own their own config section, documented alongside that command:

- [`env`](commands/env.md) — safe `.env` management
- [`resume`](commands/resume.md) — session resume across repos; `[[resume.on_update]]`, the hooks fired when claude updates
- [`launch`](commands/launch.md) — `[launch]`, per-project Claude Code / Codex / Pi profiles, `[launch.worker]`, declarative `[launch.roles.<name>]` role profiles (`--role <name>`), and `[launch.harnesses.<name>]` for other agent CLIs
- [`pr`](commands/pr.md) — `[pr]`, the clean-room reviewer's own posture
- [`proxy`](commands/proxy.md) — `[proxy.profiles]`, named profiles; `launch_profile` applies one to every launch
- [`projects` and `review`](commands/projects-and-review.md) — `[projects]`, `[[projects.wings]]`, `[review]`, `[github]`, whose repos get enumerated and where clones land
- [`github_cache`](github-cache.md#what-reads-through-it) — `[github_cache]`, `pr_ttl_seconds` (default 60) and `repo_ttl_seconds` (default 300): how long `pr dash`, `status` and `projects list` reuse a saved GitHub result. A value outside 1 to 86400 makes the file invalid
- [`bench`](commands/bench.md) — `[bench]`, interop with the local dev services
- [`k8s`](commands/k8s.md) — bounded, terminal-safe log streaming
- [`docs`](commands/docs.md) — `[docs]`, local markdown reader
- [`theme`](commands/theme.md) — `[theme]`, `[theme.colors]`, the palette every styled surface draws from
- `herdr` — `[herdr.organize]` belonged to the removed `forgectl-herdr` plugin; a valid `[herdr.organize]` table in an existing config still loads and does nothing
- [`desk`](commands/desk.md#forgectl-desk-add-file) — `[desk]`, `notify_herdr` and `notify_macos`: whether `desk add` signals the operator through herdr and macOS (both default on)
- [`attention`](commands/attention.md#config) — `[attention]`, `worker_prefix` (default `cos-`): sessions whose names start with it are tagged `origin: worker`. A refused value exits 2 and names the key
- [`sweep`](commands/sweep.md#config) — `[sweep]`, `owner`, `since` (YYYY-MM-DD), `briefs` (absolute path) and `reviewers` (cadence-review marker names that count, a claim filter): nothing is defaulted, and a missing key exits 2 and names it; `--owner`, `--since` and `--briefs` override the first three
- [`schedule`](commands/schedule.md#declaring-a-job) — `[[schedule.job]]`, the recurring jobs one agent runs. An invalid job or an unknown key exits 2 and stops every job until it is fixed
- [`surface`](#worker-profiles) — `[surface.profiles]`, the named Claude config directories a worker can run under; see [Worker profiles](#worker-profiles). `[surface.identity]`, the GitHub App workers will act as instead of you; see [Worker GitHub identity](#worker-github-identity). The `[surface.rex]`, `[surface.drain]`, `[surface.intake]` and `[surface.merge]` tables belonged to removed features; a config that still holds one loads, whatever the table says, and it does nothing

## Worker profiles

`[surface.profiles.<name>]` names a Claude config directory a coordinator worker can run under, so one machine can run workers on a second Claude account. `surface launch --worktree ... --profile <name>` sets the worker's `CLAUDE_CONFIG_DIR` to that entry's `config_dir`; the worker's transcript path follows it.

```toml
[surface.profiles.work]
config_dir = "~/.claude-work"   # absolute, or starting with "~/"
```

- `main`, or no `--profile`, keeps today's behavior: the worker inherits the launcher's `CLAUDE_CONFIG_DIR` through the worker environment allowlist. `main` cannot be defined as an entry.
- A name is 1 to 32 characters of `a-z`, `0-9`, `-` and `_`, starting with a letter or digit.
- `config_dir` is checked when the file loads: a relative path, `~user/...`, an empty value, or the home directory (`~`) or root (`/`) itself makes the file invalid, and the whole `[surface.profiles]` table is dropped, so no worker runs under a directory the loader refused. A leading `~` expands to the home directory at launch.
- A profile applies to claude workers only, and sets only `CLAUDE_CONFIG_DIR`; it adds nothing else to the worker's environment.
- `forgectl config` shows each profile's name and `config_dir` (in `--json`, `surface.profiles` is a list of `{name, config_dir}`), so you can check which accounts workers run under without a launch.

## Worker GitHub identity

`[surface.identity]` names the GitHub App workers will act as instead of you (cameronsjo/forgectl#1309, ADR-0010 2026-10-20 amendment). **Today only `forgectl doctor` reads it**: worker launches still act as you until the launch wiring in `openspec/changes/worker-github-app/` lands.

```toml
[surface.identity]
app_id = 123456                  # the App's settings page
installation_id = 7890123        # the number at the end of the installation page URL
bot_login = "forgectl-worker[bot]"
bot_user_id = 987654321          # gh api '/users/forgectl-worker%5Bbot%5D' --jq .id
# keychain_service = "forgectl-worker-app"   # the default
```

- Every key but `keychain_service` is required once the table exists. A missing key, a bad value or an unknown key makes the file invalid, and the table is kept so a worker launch refuses rather than falls back to you.
- `bot_login` is the App's slug followed by `[bot]`; the slug is lowercase letters, digits and `-`.
- The App's private key lives in the login keychain under `keychain_service`, base64-encoded, because `security find-generic-password -w` prints a multi-line secret as hex. Store it without the key reaching any process's argv (`printf` is a shell builtin, so the key stays inside the shell):

  ```bash
  printf 'add-generic-password -U -s forgectl-worker-app -a forgectl -w %s\n' \
    "$(base64 -i forgectl-worker.pem | tr -d '\n')" | security -i
  rm -P forgectl-worker.pem
  forgectl doctor   # the worker identity row should read ok
  ```

- The `worker identity` doctor row reads the key and asks GitHub whether the App, the installation, `bot_login` and `bot_user_id` agree. It mints no token. A network failure is `warn`; anything else that does not agree is `fail`, with a hint naming the key to fix.

## Theme

`[theme]` selects the palette every styled surface draws from — the TUI, huh
prompts, doctor marks, and fang's `--help` and error frames. Defaults to the
Artificer terminal palette, resolved dark.

```toml
[theme]
preset = "artificer"  # "artificer" (default) | "legacy"
mode   = "dark"       # "auto" (default) | "dark" | "light"

[theme.colors]
accent = "#dbbb6f"                                # one hex: both modes
danger = { dark = "#e6a8a2", light = "#8a2418" }  # per mode
```

`mode = "auto"` asks the terminal for its background, but only where that is
safe: both stdin and stdout must be a real TTY, `NO_COLOR` must be unset, and
`TERM` must not be `screen*` or `tmux*`. A multiplexer does not forward the
query, so **everything renders dark inside tmux** regardless of the terminal
behind it. On a light terminal inside tmux, set `mode = "light"` explicitly —
that is the case auto-detection cannot see.

**Help and errors follow the same policy.** `--help`, `--version` and error
output are rendered by [fang](https://github.com/charmbracelet/fang) v1.0.0,
which asks the terminal for its background (an OSC 11 query plus a DA1 request)
whenever stdout is a TTY, and has no option to skip it. Where forgectl's policy
refuses a probe (inside tmux/screen, with `NO_COLOR` set, with `TERM=dumb`, or
with a forced `[theme] mode`), forgectl renders fang's frames with stdin
detached from the terminal, so no query is sent and nothing waits for a reply
(#546). Where the policy allows a probe, fang still sends it: under 50 ms on a
terminal that answers, about 4.5 s per render on a bare pty that never answers
(some agent harnesses). A cancelled prompt (Esc or Ctrl+C) skips the renderer
(#1099). Piped output never queries.

A bad `[theme]` never stops the binary starting: it is reported by `doctor` and
`launch doctor`, and the default palette is used. forgectl and `forgectl-docs`
also print one `[theme] ignored` line on stderr, except under
`--json`. Run `forgectl theme show` to
see what actually resolved, including which roles came from an override and
whether any override is inert. Role names and the contrast column are
documented in [commands/theme.md](commands/theme.md).
