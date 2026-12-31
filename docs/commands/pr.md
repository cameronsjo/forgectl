# forgectl pr — the clean-room reviewer's own posture

> Part of [forgectl](../../README.md) — see the [command roster](../../README.md#command-groups).

```sh
forgectl pr <ref>                        # prepare + launch an isolated, deny-by-default review (owner/repo#N, a PR URL, or a bare N)
forgectl pr <ref> --dry-run              # resolve + print the plan, create nothing
forgectl pr prs                          # cross-repo open PRs (authored, assigned, review-requested); reviewed rows dimmed
forgectl pr prs --json                   # machine-readable JSON (safe to pipe; notes go to stderr)
forgectl pr dash                         # dashboard: active reviews, PRs awaiting you, your open PRs
forgectl pr pick                         # multiselect with both descriptors TTY; otherwise sanitized owner/repo#N rows on stdout + exit 1
forgectl pr reviewed mark <ref>          # mark a PR reviewed (dims it until the PR sees new activity)
forgectl pr reviewed unmark <ref>        # clear a PR's reviewed mark
forgectl pr reviewed sync                # prune reviewed marks for PRs that are no longer open
forgectl pr list                         # list active clean-room review sessions
forgectl pr attach <breadcrumb>          # show a review in this terminal (also: open <b>, teardown <b>)
                                          #   <breadcrumb> is the session path `pr list` prints
forgectl pr keys                         # cheatsheet for driving a review
forgectl pr findings list                # list durable findings dirs from local reviews
forgectl pr findings cleanup             # dry-run: findings dirs older than 30 days (--apply to delete)
```

When both stdin and stdout are terminals, `pr pick` keeps its existing picker.
Headless `pr pick` emits sanitized `owner/repo#N` rows and exits 1; each
printed ref is directly usable with `forgectl pr <ref>`, while `pr prs --json`
remains the stable inventory.

`pr prs` and `pr dash` search as `@me` on the configured `[github] host`
(github.com by default), whatever `GH_HOST` says in the surrounding shell.
Every PR is then viewed, cloned, and reviewed on its own host, named
explicitly: the configured host for a typed `owner/repo#N` or a listed row, a
pasted URL's host, or the checkout remote's host for a bare `N`. See
[the host pin](projects-and-review.md) for the rule.

When every gh query fails (gh not signed in, the host unreachable), neither
verb reports an empty inbox. `pr prs` exits 1; under `--json` stdout stays
empty and the one failure object's `error` carries each query's note, its
cause and fix. `pr dash` still shows the active reviews (and `--json` still
writes its document, PR sections empty) and then exits 1. One failed query
out of several is still a note and exit 0.

Any of these gh calls that goes to a host other than github.com ignores
`GH_TOKEN`, `GITHUB_TOKEN`, `GH_ENTERPRISE_TOKEN`, and
`GITHUB_ENTERPRISE_TOKEN`. The rule follows the host the call goes to, not
`[github] host`: a pasted URL or a checkout remote on a GitHub Enterprise host
needs `gh auth login --hostname <host>` for that host, even when
`[github] host` is github.com.

`forgectl branch` verifies a remote delete on the host in the remote's URL. A
GitHub Enterprise remote over plain `http` or on a nonstandard https port is
reported as unverifiable rather than checked against another host.

## Where a review runs

A review runs in a [herdr-core](../herdr.md) terminal, started with `hc run --bg --outlive-parent --no-notify` and no parent, so it outlives the command that started it and never types into another terminal. A review is not a worker: it has no ledger row and `surface` does not manage it.

**herdr-core is required to start a review.** With no `hc` on `PATH`, or no answer from it, `pr <ref>`, `pr local` and `pr pick` refuse before anything is cloned or recorded. Install herdr-core, check that `hc server status` works in the same shell, and retry. Launching starts a core if none is running. `pr list` never does.

- `pr attach <breadcrumb>` on a running review runs `hc attach` in the current terminal, and needs one. hc can't attach to a finished terminal, so on a finished review it prints everything the reviewer wrote instead, and works off a terminal too.
- To read a review yourself, run `hc read --lines 100000 <address>`. `pr list` shows the address in its last field and as `address` in `--json`. Without `--lines`, `hc read` prints only the last screen, so a long review loses its start.
- `pr open <breadcrumb>` starts a shell in the clean room, in an hc terminal of its own, and attaches to it. The shell takes no review slot. Teardown does not end it, so an open shell is left in a removed directory, and hc keeps the terminal after you exit: remove it with `hc rm <address>`.
- hc names are at most 32 characters, so the terminal's name is a short form for people. forgectl finds a review by what it recorded (below) and by the `forgectl.review` label, never by that name.
- When `herdr-app` is on `PATH`, the terminal is labeled for the space holding the terminal you launched from, or else the active space, so it shows there. If the space can't be read, the review runs without the label.

**Reviews an older forgectl started in tmux.** This build cannot see tmux. Such a review still shows in `pr list`, with the status `?` and `started by an older forgectl` in field 7. It takes no review slot and never blocks a launch, a new review of the same PR included. `pr attach`, `pr teardown`, `pr cleanup`, `pr repair` and `repair --prune` refuse it and change nothing: neither the record nor the clean room is removed, because the review may still be running. There are two ways out:

- Finish it, or tear it down, with the forgectl release that started it. Do this before you upgrade if you can.
- Or close its tmux window by hand, then delete the record file and the workspace it names. The refusal prints both paths.

A record that never got as far as starting its review has nothing in tmux, so `pr teardown` still removes it. An older forgectl cannot read a record this version writes.

The `[pr]` section configures `forgectl pr` independently of whatever repo a review happens to land in:

```toml
[pr]
max_concurrent = 4         # reviews allowed to run at once; <= 0 = default (4)
model  = "opus"            # reviewer model; unset = the ambient launch profile's
effort = "xhigh"           # reviewer effort; unset = derived from the reviewer model
```

`model` and `effort` exist because a review's posture should follow *the review*, not the checkout it is pointed at. Setting `model` **discards** the ambient repo's effort and re-derives from the new model — otherwise reviewing a sonnet-pinned repo with `[pr] model = "opus"` would ship `--model opus --effort high`, the exact mispairing the knob exists to prevent. Setting `effort` overrides everything.

**These two keys are the whole surface, by design.** The Claude clean-room review is launched with `--permission-mode plan`, though the environment scrub makes Claude Code run it in default mode, which in this non-interactive run still refuses every action the allow-list doesn't grant. It never runs with `--allow-dangerously-skip-permissions`. It always runs with `--strict-mcp-config` and without your ambient `add_dir`, because the workspace under review may hold a third party's checkout. That posture is forgectl's control, not an operator preference, and no `[pr]` key can reach it. A value starting with `-` is refused before dispatch, since both land next to those flags in the argv.

**The Claude reviewer loads no settings file, and runs its shell commands under Claude Code's sandbox.** The workspace is the PR head, so any `.claude/` settings in it are the PR author's. Claude Code merges settings lists from every file it loads, and runs hooks from those files at startup outside any sandbox. So the reviewer starts with `--setting-sources ""`, which loads no user, project or local settings file. Its whole configuration is passed with `--settings`: the permission profile, the sandbox block and `disableAllHooks`. The document is a read-only file in a read-only dir of its own beside the workspace, not inline JSON, and teardown removes that dir. Passed inline, Claude Code would keep a copy of it inside the one temp directory the reviewer may write to. forgectl writes nothing into the workspace. Your own `~/.claude/settings.json` is not loaded for the reviewer either. Authentication doesn't live there, but an `apiKeyHelper` or an `env` block there won't reach the review.

The allow-list names commands, but an allowed command still accepts every flag it has, and one read-only git command takes a flag that writes a file git later runs a command from. The sandbox (Seatbelt on macOS, bubblewrap on Linux) is what refuses that write. It denies Bash writes to the workspace and to the shared git directory of a `pr local` worktree, though the findings dir and the `claude-<uid>` dir inside the review's own temp dir stay writable. So do the paths Claude Code's sandbox always allows: on macOS these include `/tmp/claude` and `/private/tmp/claude` (no uid suffix), which forgectl does not deny. Each review gets a private, 0700 temp dir (`TMPDIR` and `CLAUDE_CODE_TMPDIR` point at it), and teardown removes it with the workspace. The dir's path is kept short, usually directly under `/tmp`: Claude Code gives the reviewer's Bash the `claude-<uid>` dir inside it only when that path fits in 44 bytes. With a longer path it silently falls back. In Claude Code 2.1.289 the fallback is the shared `/tmp/claude-<uid>`, whatever `TMPDIR` says. In 2.1.299 it is `claude-<uid>` under `TMPDIR`, which forgectl points at the private dir, so there it stays private. If no short enough place exists, the review is refused. The temp dir's name, and the settings dir's, carry the workspace's own random suffix plus a fresh random part. So another user who can see the workspace's name can't make either first, and teardown never matches another review's dirs. Teardown removes only directories you own, and leaves anything else under a matching name alone. The sandbox also denies writes to the `claude-<uid>` temp dirs your other Claude Code sessions share: the one beside the workspace, the one under your `TMPDIR`, `/tmp/claude-<uid>`, and on macOS `/private/tmp/claude-<uid>`. If Claude Code ever handed the reviewer's Bash one of those anyway, the reviewer's commands would fail rather than write there. On Linux with bubblewrap (Claude Code 2.1.299) this was checked: the reviewer's Bash got the private dir, and writes to the shared dir failed. On macOS this has not been checked yet. Claude Code 2.1.289 there gave the reviewer's Bash the shared `/tmp/claude-<uid>` when the private dir sat under the long `/var/folders/...` temp dir. The 44-byte fallback in that version's code would explain that, but the cause is unconfirmed until a live re-check. If a shared `claude-<uid>` path is a link to a directory holding the workspace or the private temp dir, the review is refused and the error names the link. If you run forgectl from a shell whose `TMPDIR` is itself a `claude-<uid>` dir, as it is inside a Claude Code session, forgectl makes the review's workspace and dirs outside it, in that dir's parent (usually `/tmp`). If that parent isn't a usable directory, the review is refused. It limits network to the PR's own GitHub host, or none for `pr local`, and allows no unsandboxed retry. Its boolean weakening switches are written as false, and the list-valued ones that would widen it are never set. Reads are narrowed only for common credential stores: SSH and GPG keys, cloud and container credentials (AWS, Azure, gcloud, kube, docker), sops and age keys (including macOS's `~/Library/Application Support/sops/age/keys.txt`), `~/.netrc`, git, npm, PyPI, cargo, gem, Maven, Terraform (including `~/.terraformrc` and `~/terraform.rc`), Vault and Postgres credentials, password stores and keyrings, 1Password and rclone config, and Claude Code's, Anthropic's and Codex's own logins. Where an environment variable moves one of those stores, the moved path is denied too. The variables are `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `CLOUDSDK_CONFIG`, `AWS_SHARED_CREDENTIALS_FILE`, `AWS_CONFIG_FILE`, `AWS_WEB_IDENTITY_TOKEN_FILE`, `AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE`, `GOOGLE_APPLICATION_CREDENTIALS`, `AZURE_CONFIG_DIR`, `AZURE_CLIENT_CERTIFICATE_PATH`, `AZURE_FEDERATED_TOKEN_FILE`, `KUBECONFIG` (each entry), `GNUPGHOME`, `DOCKER_CONFIG`, `PASSWORD_STORE_DIR`, `PGPASSFILE`, `NPM_CONFIG_USERCONFIG` (and `npm_config_userconfig`), `CARGO_HOME`, `TF_CLI_CONFIG_FILE`, `SOPS_AGE_KEY_FILE`, `CLAUDE_CONFIG_DIR`, `ANTHROPIC_CONFIG_DIR`, `ANTHROPIC_IDENTITY_TOKEN_FILE`, `CLAUDE_CODE_CLIENT_KEY`, `CODEX_HOME`, and `GH_CONFIG_DIR` for `pr local`. The denies use forgectl's own value for each variable. The review is given that same value, or has the variable unset when forgectl has none, so it can't pick up a store forgectl did not check. A value that isn't an absolute path, or that has a `..` element, is unset rather than denied. A store can be a symlink, sit under one, or hold links itself, as a dotfiles folder often sets up; the real file or folder behind each link is denied too. So any file you link into a store is unreadable to the reviewer everywhere, except the system's own public CA bundle. A review is refused with an error naming the path when a link's target can't be denied. That happens when its path holds a pattern character such as `[` or `(`, or when it is or holds something the review needs: its own directories, or in a PR review gh's config and the CA bundles. It is also refused if the stores hold more than 200,000 files and folders together, or link to more than 1,000, which is more than the sandbox handles; link whole folders instead of single files. `--dry-run` reports all of these except a link to the review's own directories, which don't exist yet. A folder in a store that you can't open, such as one `sudo docker` left behind, is skipped with a warning, so a file linked from inside it is not denied. A link made after the review starts isn't followed, nor is one to a volume that wasn't mounted then. Both the permission rules and the sandbox deny all of those paths; anything else you can read, a sandboxed command can read too. On Linux, install `bubblewrap` and `socat` first; without them `forgectl pr` refuses to dispatch the Claude reviewer and says so. Before every dispatch, `forgectl pr` also checks the installed `claude`. It must be version 2.1.284 or later, and `claude doctor` must accept the exact settings document the reviewer will get. If either check fails, the review is refused rather than run without its sandbox: a document Claude Code rejects is otherwise dropped silently, and with it the sandbox, the permission rules and the hooks-off switch. On macOS the review also sets `SSL_CERT_FILE`: Go programs such as `gh` can't reach the system trust service under Seatbelt, so without a CA bundle file every allow-listed `gh` read fails certificate verification. It uses your own `SSL_CERT_FILE` if it names a readable file, and `/etc/ssl/cert.pem` otherwise. `--agent codex` is unaffected: it runs under Codex's own `--sandbox`. Reviews also pin `GIT_CONFIG_NOSYSTEM` and command-scope `core.fsmonitor=false` / `core.hooksPath=/dev/null`, as defence in depth.

**In a PR review, the gh token is readable by the model.** `~/.config/gh` (or `GH_CONFIG_DIR`) is left readable because the review's `gh` reads authenticate from it, so a prompt-injected review can read the token stored there. `pr local` denies it. This is an accepted residual. If you review untrusted PRs, log gh in to those hosts with a token that can only read.

**The reviewer's environment is scrubbed.** The review sets `CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1`, so Claude Code strips credential-shaped variables (`ANTHROPIC_API_KEY`, `AWS_SECRET_ACCESS_KEY`, `*_TOKEN`, `*_SECRET` and others) and credential-path variables (`GH_CONFIG_DIR`, `XDG_CONFIG_HOME` and others) from every command the reviewer runs, and refuses commands that name `/proc/*/environ`. It keeps `GH_TOKEN` and `GITHUB_TOKEN`, so gh still authenticates from them. The same applies to those variables as to the stored gh token: the model can see them. The scrub also strips `GH_CONFIG_DIR`. If your gh config is relocated and `GH_TOKEN` isn't set, a PR review's gh reads go out unauthenticated; setting `GH_TOKEN` in the environment you run forgectl from avoids that. The scrub also makes Claude Code run the reviewer in its default permission mode rather than plan mode. In this non-interactive run, default mode still refuses every action the allow-list doesn't grant. One effect is that `pr local` can now write its findings file, which plan mode had blocked.

**`model` is deliberately not checked against a list of known models.** `effort` is an enum of five levels, so a typo there is caught before dispatch; `model` is not, because the value space is effectively open — the aliases (`opus`, `sonnet`, `fable`), their undocumented context-window variants (`opus[1m]`), and arbitrary full ids (`claude-opus-5`) all have to keep working. An allowlist would buy little and would break legitimate pins the day a new model ships.

A mistyped `model` therefore reaches the agent, which rejects it a few seconds after dispatch and exits. hc keeps the finished terminal, so its error is still there: `forgectl pr attach <breadcrumb>` prints it. `forgectl pr list` shows it as `finished`. The output is tab-separated — aligned below for readability.

```
cameronsjo/forgectl#42   2026-08-04T09:12:31Z  …/forgectl/pr-sessions/cameronsjo-forgectl-42-….json   live
cameronsjo/forgectl#41   2026-08-04T09:10:02Z  …/forgectl/pr-sessions/cameronsjo-forgectl-41-….json   finished
cameronsjo/forgectl#39   2026-08-03T16:41:55Z  …/forgectl/pr-sessions/cameronsjo-forgectl-39-….json   workspace missing
```

The status is field 4 and the recorded phase is field 5, both appended rather than inserted, so the breadcrumb stays field 3 for anything already parsing this output. Status is what the review's host *observes* right now; phase is what the session record *says* (`-` on a record written before phases existed). A disagreement between the two is what `pr repair` settles. `pr list --json` carries the same `phase` key. The reason is field 6, appended the same way: for a `needs-repair` row it is why the session needs repair, capped exactly as `pr dash` shows it (200 characters, then a truncation marker) with tabs and newlines flattened, so it is visible without running `pr repair`; on every other row the field is empty (the row ends in a tab). `--json` carries the same text as `repair_reason` on every row (`""` unless the record is needs-repair), the same key and shape `pr dash --json` uses. `pr repair --json` still has the full untruncated reason. The note is field 7, `note` in `--json`: `started by an older forgectl`, or empty. The hc address is field 8, `address` in `--json`: `t7`, or empty when the record holds none.

**Session records are versioned as of this release.** A record written with a phase carries `version: 2`, and an older forgectl cannot read it: `pr teardown` refuses such a record loudly, but `pr list` on an older build skips it and prints fewer rows with exit 0 and no message. Upgrade rather than downgrade; there is no migration back. A current build does the opposite for records *it* cannot read (a torn file, or a record from a newer build): `pr list` still exits 0 and prints `N record(s) could not be read` on stderr, and any command that counts records to make a decision refuses instead of proceeding on a short count. `scripts/verify-v2-list-surfaces-unreadable.sh` re-proves that behaviour against a built binary.

A breadcrumb's filename is the one field here that is read off disk rather than parsed, so a name carrying terminal control or bidi characters is escaped as a Go-quoted literal instead of being printed raw. The escaping is conditional: an ordinary path prints verbatim, so field 3 remains exactly the argument `pr teardown` takes. `pr dash` quotes the path unconditionally — it is a human view, not a parsing target.

`live` means the review is running. `finished` means its program has exited and hc still holds its terminal; it takes no slot, and `pr teardown <breadcrumb>` ends the terminal with the session. `terminal gone` means hc proved it holds no such terminal. `?` means herdr-core could not tell about that one review: no core is running, the core that answers is not the one the review started on, or the terminal could not be read. It says nothing about the other rows, and the command still succeeds. Each row is about its own record: a parked record and a running review of the same PR show different statuses.

A review an older forgectl started in tmux is always `?`: [this build cannot look](#where-a-review-runs).

`workspace missing` means the clean-room directory itself is gone — usually because you deleted it by hand, or the OS reclaimed its temp root. The breadcrumb outlived what it described. `pr teardown <breadcrumb>` removes the leftover record: it ends the review's hc terminal if hc still holds one, then unlinks the breadcrumb, with no workspace removal, quarantine restore or git. A review an older forgectl started in tmux is refused here too: its window may still be open. `pr cleanup <YYYY-MM-DD>` sweeps these up by date alongside live sessions.

A `pr list` of nothing but these rows asks no host anything.

`pr teardown` and `pr cleanup` write an intent line to `<sessions dir>/repair.jsonl` before they remove anything and complete it afterwards — the same pair `pr repair --apply` writes, for the same reason: once the record is gone, that line is the only thing left naming the clean room. `pr findings cleanup --apply` writes the same pair for each findings dir it removes ([below](#findings-from-local-reviews)). `forgectl pr history` shows all four verbs.

Teardown refuses rather than guesses. It re-checks the breadcrumb's identity and exact contents, and re-confirms the workspace is still absent, immediately before unlinking; anything that changed underneath it — the file rewritten, replaced, or swapped for a symlink, the workspace reappearing — is a refusal that leaves the record in place. A record whose workspace exists but is not a forgectl sandbox is neither live nor cleanly missing, so it is left alone entirely: `pr list` skips it and teardown refuses it. That state means something unexpected wrote to the session-state dir, and deleting it on a guess would destroy the evidence. A refusal writes no audit line at all, because nothing happened; a teardown that started and then hit drift completes its line as `failed`, so a line with no completion beside it still means only one thing — a removal that died mid-way.

**Teardown ends the review first**, and removes nothing unless herdr-core proved the review is over. What it checks is what the record holds: which core the review started on, the terminal's address, and when that terminal was created. An address alone is not enough, because hc can hand it out again. The record gets the core and an ownership tag *before* the review starts, and the address after, so a crash in between still leaves a way to find the terminal.

| What herdr-core says | What teardown does |
|---|---|
| The recorded terminal is there, live or finished | Ends it, then removes the workspace and the record |
| That core has no terminal at the address, or one created at another time | The review is gone; removes the workspace and the record |
| A different core answers | Removes nothing |
| No answer in time, an error, or a terminal whose ownership label changed | Removes nothing |
| Nothing recorded to go by, and two terminals carry the review's label | Removes nothing |

**A different core never means the review is gone.** A core restarted after losing its state file reports a new id while its terminals keep running. Check `HC_SESSION` first. `hc get <address>` then shows whether the review still runs; the refusal names the address. If you have checked that it does not, and that core is never coming back, delete the record file and the workspace it names by hand.

When teardown removes nothing, it parks the record in `needs-repair` with a reason, keeps the workspace and the recorded identity, exits non-zero, and prints a note on stderr. Run `pr teardown` again once herdr-core answers.

All of this happens while teardown holds the pr lifecycle lock, within one 3-second budget. Every other host read made under the lock has the same bound: the slot count behind `pr <ref>` and `pr pick`, and the checks in `pr repair`. `pr attach` doesn't take the lock, but its lookup gets the same bound.

`pr cleanup` holds the lock for its whole sweep. Ending each session's review gets its own 3-second bound, so a slow but responsive host never cuts a sweep short. Once one of them actually times out, the rest of the sessions with a review to end are skipped and left untouched, so a wedged host holds the lock for one timeout, not one per session. Sessions with no review to end are still cleaned up. On stderr, `pr cleanup` prints one line for each session it didn't remove, worded for that session (timed out and parked, timed out and not parked, state unreadable, skipped, or failed), and the error gives the number removed and the number not removed. It exits non-zero if any session wasn't removed. The restore and workspace removal that follow a successful kill are local file operations with no such bound.

## Phases, and settling a session that got stuck

A review session is recorded before it is dispatched, not after, so a crash at any point leaves a record that says where it died rather than a record that lies. The phase is what that record *says*; whether the review is running is observed separately, every time.

| Phase | What it means | Holds a slot? |
|---|---|---|
| `queued` | Intent only. No clean room, nothing dispatched. | no |
| `preparing` | A slot is reserved and the clone is in flight. | yes |
| `prepared` | The clean room exists; nothing has launched. | yes |
| `launching` | Written and fsynced *before* hc is asked to start anything, with the core and tag it will be started under. | yes |
| `active` | The review was started, and its terminal is recorded. | while it runs, or while herdr-core can't tell; not once finished |
| `needs-repair` | A step could not prove its own outcome. Always carries a reason. | only while its review is seen running |
| `-` | A record written before phases existed. | no |

The slot accounting is why `preparing`, `prepared`, and `launching` count: each has claimed capacity that no terminal reflects yet. `needs-repair` is deliberately released so a crashed session cannot hold a slot forever — it is visible to `pr repair` and it is your call.

## The concurrency cap on every launch path

`[pr] max_concurrent` (default 4) governs every way a review can start, not just bulk `pr pick`: `forgectl pr <ref>` and `forgectl pr local` both reserve a slot before doing any work, under the same lock and the same accounting `pr pick` already used. At the cap, `pr <ref>` and `pr local` refuse with nothing prepared — no workspace, no clean room, no record beyond what was already there:

```
review cap reached (max 4, 4 running) — nothing prepared.
  see them:   forgectl pr list
  raise it:   [pr] max_concurrent in config.toml
```

`forgectl pr pick` extends the same rule to bulk: it launches what fits and names every PR it did not start, on stderr. It exits 0 when it started at least one review and 1 when it had PRs to start and started none.

**Older `queued` records.** Earlier versions could defer a review to a queue (`pr <ref> --queue`, `pr queue`, `pr drain`). That queue is gone and nothing starts a deferred review now. A `queued` record still on disk shows in `pr list` with phase `queued`, holds no slot and blocks no launch. Launching the same PR takes the record over; `forgectl pr teardown <breadcrumb>` discards it.

`forgectl pr repair` with no arguments lists every record in one of those unsettled phases, with the reason it carries, whether its review is running (`?` when its host can't tell), and whether its clean room still exists. It exits 1 when anything needs settling — in both output shapes, so `--json` hears the same answer the human text gives — and 0 when nothing does.

A record this build **cannot read** — a torn write, a hand edit, a record a newer forgectl wrote — is listed too, as a row whose phase and outcome are both `unreadable`, carrying the path and the decode error. That row is the most urgent one in the report: every command that counts records refuses while it exists, so an unreadable record blocks every launch.

Only `--forget-if-absent` can settle it, and it **sets the record aside rather than removing it** — the file is renamed to `<name>.json.unreadable-<timestamp>`, which clears the block (every enumeration filters on `.json`) while the bytes stay on disk for whoever can read them. That matters because "cannot read" is a wider class than a torn file: a perfectly intact record written by a *newer* forgectl, describing a live session with a live clean room, lands here too, and deleting it would orphan that directory with nothing naming it.

Three things guard the set-aside, because it is the only arm that cannot prove what it is acting on. It reads the `ref` out of the raw bytes on a best-effort basis and **refuses while that ref's review is live**, or its host can't tell — the newer-forgectl case, settled by the build that owns it rather than by this one. It takes the same confirmation as `--rollback` (`--yes` off a terminal). And its audit row carries the record's own bytes, capped, clamped, and shrunk until the row fits its line limit — the row records how many bytes there were and says so when it had to truncate, because every other field in that row is derived from a decode that did not happen, and the row must never be the reason a set-aside fails.

**That ref read is best-effort, and it often finds nothing.** A torn write — the canonical corrupt record — yields no `ref` at all, so the liveness refusal cannot run, and the record is set aside **without a liveness check**. It is not refused: refusing there would refuse exactly the record class this arm exists to clear, leaving a manual `rm` as the only escape again. Instead the gap is said out loud — the report leaves `window_live` at `?` rather than claiming `not running`, a warning names the file, and the confirmation prompt carries the line `no ref could be read, so whether its review window is live was not checked`. The intact newer-forgectl record is the case that *does* carry a readable ref, and it is the case the guard was built for.

A set-aside file sits outside every enumeration by design, so `pr list`, `pr teardown`, `pr cleanup`, and the ordinary `pr repair` arms all ignore it — which is what makes the rename safe. **One verb removes it, and only once it is old: `pr repair --prune`.**

```bash
forgectl pr repair --prune                                  # reap set-aside records, compact the audit log
forgectl pr repair --prune --dry-run                        # what it would do, touching nothing
forgectl pr repair --prune --older-than 7d --log-retention 30d
```

`--older-than` defaults to **30d** and `--log-retention` to **90d**; both refuse anything under an hour, and both refuse outside `--prune` rather than being silently ignored. The hour floor is not just a guard against zero — `--older-than 1ns` puts every record past retention just as completely, and that is what a unit typo produces.

**The grammar is closed in both directions.** `--prune` refuses `--apply`, `--history`, any of the three `--apply` modes, and a positional breadcrumb, each naming both sides. The breadcrumb refusal is the one that matters most: the operand reads as "sweep this one record", the sweep is directory-wide and unlinks, and `--yes` skips the prompt that would have shown the real file count. Every one of these is settled before any I/O. `--prune` exits **0** on success: it is an action, not a survey, so "how many files did you remove" is not a question the exit code answers.

**A file's age comes from its NAME, never its mtime.** A rename preserves mtime, so a set-aside file's mtime dates the record's last write — usually long before it was set aside, which would hand it to the sweep early. The set-aside second is stamped into the name once (`<name>.json.unreadable-<unix>`, plus a random suffix when two land in the same second), and that stamp is the only clock this reads. **A name whose stamp cannot be read is listed and kept, never removed** — deleting a file whose age nothing established is the one outcome no retention window justifies.

**A stamp before 2025-01-01 is treated the same way: a clock that lied, not an old file.** The stamp is written from `time.Now()`, so a host that sets a record aside before NTP has synced names it at 1970 — which reads as decades of age, past every window, and the next sweep would unlink a record seconds old. Below that floor the name counts as undated, and the row says the clock was not trusted rather than that the name was unreadable. A stamp in the *future* needs no floor: it yields a negative age, which is inside every window, so the file is kept as young.

`--prune` is the only repair arm that **unlinks** rather than renames, so it refuses in four directions, each per file rather than for the whole sweep: a record whose ref names a **live or finished review**; a ref-bearing record whose **host can't tell** (a ref-less record names no review, so it proceeds); a file that is **no longer a regular file**; and a file whose bytes **changed** between the enumeration and the re-read through the pinned directory handle. Off a terminal it requires `--yes` — except when there is nothing to do, which returns before the gate, and under `--dry-run`, which has nothing to confirm. Each removal writes its intent row, carrying the file's own bytes, **before** the unlink: once the file is gone that row is the only trace it ever existed.

## Repair runbook

Gather the evidence first, in this order:

1. `forgectl pr repair --json` — what the records say, and what was observed beside them.
2. `hc ls --all` — the ground truth the report's `window_live` column came from. It says nothing about a review an older forgectl started in tmux; look at tmux yourself.
3. `git -C <workspace> status` in any clean room the report names — whether there is work in it you care about.

Then settle each record with exactly one of three modes:

```bash
forgectl pr repair <breadcrumb> --apply --adopt-window       # the review is really there; record it
forgectl pr repair <breadcrumb> --apply --rollback           # remove the clean room and the record
forgectl pr repair <breadcrumb> --apply --forget-if-absent   # remove only a record whose review and clean room are both gone
```

**`--rollback` is the default when no review is running and there is nothing in the workspace you want.** Reach for `--adopt-window` when the review is live and the record simply lost track of it — after a crash between the start and the record write, which is exactly what a `launching` record with a live review means. For a finished review use `pr teardown`, which ends its terminal; the other two modes refuse while hc still holds it.

`--adopt-window` takes no operand, on purpose: the review is found the same way every other verb finds it, so no operator-supplied target can steer it. It also refuses when the clean room is not a live forgectl workspace, because adopting promotes the record to one `pr teardown` will remove.

`--rollback` refuses while the review is live or finished, refuses when its host can't tell (that is not proof it is gone), and refuses a recorded workspace that is neither a live clean room nor cleanly absent. Off a terminal it requires `--yes`; on one it asks a question that names the removal, separately from the gate that approves posting a review. `--dry-run` prints what any mode would do and touches nothing — including off a terminal, where it needs no `--yes`, because there is nothing to confirm.

Every refusal happens **before** the intent row is written. A row with no completion beside it is the signal that a rollback died mid-delete, so a refused mutation that wrote one would forge exactly that signal and send someone hunting a directory nothing ever touched.

Every destructive session verb — `pr teardown`, `pr cleanup`, `pr findings cleanup --apply`, and every `pr repair --apply` — writes a line to `<sessions dir>/repair.jsonl` **before** it mutates anything and completes that line afterwards. That ordering is what makes a half-finished rollback recoverable: once the record is gone, the intent row is the only thing left naming the clean room on disk. `forgectl pr history [--json]` reads it back (`forgectl pr repair --history` is the same view under its older spelling and stays as an alias), and each row carries a `verb` column saying which command wrote it (`-` on a row written before that column existed — never read as a repair). The file keeps the name `repair.jsonl` so existing trails stay readable. The trail is a record of what the tools did, not a tamper-proof one: appends are serialised by the lifecycle lock, which is advisory, so a process of the same user that writes to `repair.jsonl` without taking it can interleave with an append (and a rolled-back short write can cut its bytes). That writer already owns the whole 0700 sessions directory and can forge or delete any row directly, so this is documented as an accepted residual rather than guarded against. `pr history` shows the newest 2000 rows and says on stderr how many older rows it left out; a line over 8 KiB is skipped rather than failing the read. `--json` prints a bare array of rows, and every note stays on stderr, so the array keeps its shape. When rows were omitted, a second stderr note says how many of them are intents with no completion anywhere in the log — a mutation that died mid-way, and the one row type `--prune` keeps at any age — rendered "at least N" if the count hit its tracking cap (10,000). Only decodable rows are counted; an undecodable line stays in the skipped count and is never attributed. Read `repair.jsonl` directly to find them. A `findings-cleanup` row names no session: its `record_path` is the findings dir it removed, its detail is that dir's size, and its ref is empty.

`--prune` compacts that log, and **what it keeps unconditionally is the point**. It drops one thing only: an intent row with an `applied` or `failed` completion beside it, both older than `--log-retention`. Everything else survives at any age — an **unpaired intent** (that is the signal a repair died mid-delete, and its workspace field is the only pointer left to a possibly-orphaned clean room), a line that **does not parse** (nothing may drop what it cannot read, and it is preserved byte for byte), a row carrying **no timestamp** (no age was established, so no retention decision exists) and every row sharing its id, and a pair **straddling the cutoff**, which is kept whole so a completion can never outlive the intent it settles.

The rewrite is a temp file, fsynced, renamed over the log, with the directory fsynced after — and its own intent row is appended to the **live** log first, then carried into the replacement. So a crash before the rename leaves the intact old log plus one dangling intent, which reads as "a compaction started"; a crash after leaves the new log carrying the same row, which reads as "a compaction happened". There is no window in which the log is shorter than it should be with nothing saying why.

**`pr list` is the after-the-fact view; the launch commands check the same thing at dispatch time.** Once every review is started, forgectl waits **eight seconds**, lists reviews exactly once, and reports any that has already stopped. Eight seconds is the observed window in which a rejected `model` gets rejected — long enough to catch it, short enough not to stall the command. It is a bounded observation, not a guarantee: an agent that dies at nine seconds still dispatches "successfully", and `pr list` remains the way to find it later.

The check for herdr-core runs before any clean room or breadcrumb exists, so a refusal there leaves neither behind. What this does **not** cover is a failure after preparation — an invalid reviewer profile, a refused provenance, or herdr-core going away between this check and the launch: those deliberately leave the workspace and a `needs-repair` record in place. `pr teardown` clears them. If herdr-core's id changes between the record write and the start, the launch refuses rather than start a review its record would not find.

**The reviewer gets a complete environment, and hc never sees it.** hc gives a program nothing from your shell, so forgectl builds the whole environment: your shell's, minus the two groups below, then the bench telemetry and `[proxy] launch_profile` values `forgectl launch` uses, then the review's own pins, then its removals. **Every other variable you export reaches the reviewer's process**, not only `GH_TOKEN`: an API key loaded by direnv or a service token is there too. Claude Code hides the credential-shaped ones from the commands its reviewer runs. Codex hides none, and can run any command. To keep one out, unset it in the shell you run `forgectl pr` from. The environment and the reviewer's command line go over a private socket, as in `surface launch`; `hc`'s command line carries only the bootstrap command.

- **Variables that describe the launching session are removed.** These are the Claude Code, Codex and pi session variables, everything starting `HC_`, `OSC7577_`, `HERDR_`, `CMUX_`, `TMUX`, `REX_` or `FORGECTL_`, and the rest of what `desk run` refuses. `FORGECTL_DRAIN_WORKER` stays, because it is a restriction. forgectl's own `hc` calls still use your `HC_SESSION` and `HC_SOCKET`, so the review starts on the core you selected.
- **Variables that point git somewhere else are removed.** `GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE`, `GIT_CONFIG_PARAMETERS`, `GIT_EXTERNAL_DIFF` and the like would make the reviewer read another repository, and `GIT_EXEC_PATH`, `GIT_ATTR_SOURCE`, `GIT_NAMESPACE`, `GIT_DIFF_OPTS` and `GIT_*_PATHSPECS` would change what it reads there. A git alias or hook exports some of them. `GIT_CONFIG_GLOBAL` stays: it names your own git configuration.

The Claude reviewer loads no settings file, so model access you configure through variables is kept for it:

- **Provider:** `CLAUDE_CODE_USE_BEDROCK`, `CLAUDE_CODE_USE_MANTLE`, `CLAUDE_CODE_USE_ANTHROPIC_AWS`, `CLAUDE_CODE_USE_VERTEX`, `CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD` and `CLAUDE_CODE_USE_FOUNDRY`, each with its `CLAUDE_CODE_SKIP_*_AUTH` partner.
- **Sign-in:** `CLAUDE_CODE_OAUTH_TOKEN`, `CLAUDE_CODE_AWS_CHAIN_RESOLVE_TIMEOUT_MS`, `CLAUDE_CODE_GOOGLE_CREDENTIAL_HOSTS`, and the client certificate variables `CLAUDE_CODE_CLIENT_CERT`, `CLAUDE_CODE_CLIENT_KEY` and `CLAUDE_CODE_CLIENT_KEY_PASSPHRASE`.
- **Gateway or proxy:** `CLAUDE_CODE_CERT_STORE`, `CLAUDE_CODE_DISABLE_LOOPED_CROSS_CERT_DROP`, `CLAUDE_CODE_PROXY_RESOLVES_HOSTS`, `CLAUDE_CODE_GZIP_REQUEST_BODIES`, `CLAUDE_CODE_DISABLE_RESPONSE_COMPRESSION`, `CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS`, `CLAUDE_CODE_DISABLE_STRUCTURED_OUTPUTS`, `CLAUDE_CODE_DISABLE_THINKING`, `CLAUDE_CODE_DISABLE_NONSTREAMING_FALLBACK`, `CLAUDE_STREAM_FIRST_BYTE_TIMEOUT_MS`, `CLAUDE_CODE_DISABLE_BEDROCK_CONTENT_TYPE_GUARD` and `CLAUDE_CODE_DISABLE_BEDROCK_CONTENT_TYPE_DEFAULT`.
- **Traffic:** `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC`.

Other `CLAUDE_` variables are dropped, except `CLAUDE_CONFIG_DIR`. The review's own pins win over anything kept. Variables with other prefixes, such as `ANTHROPIC_BASE_URL` and `AWS_PROFILE`, reach the reviewer like the rest of your shell. A login that only your settings file configures, such as `apiKeyHelper`, does not.

A `launch_profile` variable that the launch would remove is still set empty, and a URL carrying `user:pass@` or a query string (`?api_key=…`) is still refused before the review starts. The refusal names the config setting to fix, and `forgectl launch doctor` reports it too. A bad `launch_profile` fails the launch before anything is recorded; `pr list` and `pr teardown` do not read it and keep working.

When verification reports a review stopped, `forgectl pr list` shows which one, `forgectl pr attach <breadcrumb>` prints what it wrote, and `forgectl pr teardown <breadcrumb>` discards it. When herdr-core could not be read at all, the command says exactly that instead of naming any review; an unreadable host is not evidence of a dead review.

`--no-verify` skips the eight-second wait and the check after it, and nothing else. It is not an escape from the herdr-core check, the concurrency cap, or identity capture — it only trades post-dispatch confirmation for an immediate return.

## Findings from local reviews

A `forgectl pr local` review leaves one durable deliverable behind: a `forgectl-findings-<random>` directory under the findings store, outside the disposable clean room. `pr findings` is the reclaim path for that store.

```sh
forgectl pr findings list [--json]                              # one row per findings dir: path, modified time, size
forgectl pr findings cleanup [--older-than 720h]                # dry-run: what would be removed
forgectl pr findings cleanup [--older-than 720h] --json         # {"paths":[...],"count":N}; refused with --apply
forgectl pr findings cleanup [--older-than 720h] --apply        # remove them, after a confirmation prompt
```

`cleanup` is a dry run unless `--apply` is given. `--older-than` defaults to 720h (30 days) and refuses a negative value; `0` means every findings dir. It only ever considers plain directories directly under the findings store: a symlink or a stray file there is left alone, and it never touches a review workspace or a live session.

Before it considers anything, `cleanup` checks the store itself, at the directory a symlinked store resolves to: it must be owned by you and must not be group- or world-writable, because anyone else who can write there could plant or swap the dirs cleanup would judge and remove. A store that fails either check stops the run with one error that does not print the store's path; `chmod go-w` on the store fixes the mode case. `list` makes the same check and refuses the same way, and so does the owner marker `pr local` writes into a new findings dir: that dir is then left unmarked, which cleanup keeps. A store that exists but cannot be opened also stops the run with one error, and a store that does not exist yet has nothing to clean.

A findings dir whose review is still running is never offered, even at `--older-than 0`. `pr local` writes a `.forgectl-owner` marker into each findings dir it creates, and the marker names the review's session record. While that record exists the dir is kept, and once the record is gone (after `pr teardown`, `pr cleanup`, or a repair that removed it) the dir becomes reclaimable. A marker that is oversized, a FIFO or other non-regular file, or a complete line that names no session record counts as stale. A findings dir with no marker, with an empty marker or one cut off before its final newline, or with a marker that exists but cannot be opened (a symlink, a permission error, an I/O or file-descriptor failure) is skipped, and each run prints one warning with the count of such dirs; a marker that fails to open also gets its own warning naming the error. That covers a dir made by a forgectl from before the marker existed, a review that is still starting up, and a marker write that failed. Remove an unmarked dir by hand once you know no review is using it.

Two leftovers are fail-safe rather than swept. A `.forgectl-owner.tmp` left by a crash mid-write is never read and never swept on its own, and the dir it sits in reads as unmarked and is kept. The marker is published with a hard link, so on a filesystem without hard links every findings dir stays unmarked and is kept.

`--apply` scans once and removes exactly the set it showed you. Each dir is re-checked at removal time — it must still exist, still be a plain directory, still open through the findings store as that same directory, and still have no live owner — and one that stopped qualifying is skipped with a logged note and no audit row, because nothing happened to it. Each removal takes the pr lifecycle lock and writes the same intent-then-completion pair to `<sessions dir>/repair.jsonl` that `pr teardown` does, with verb `findings-cleanup`, so `forgectl pr history` shows it. The run stops at the first error — a busy lock, an audit row that could not be written (that dir is left in place), or a failed removal — and leaves every dir after it untouched. Dirs removed before the error stay removed, and each has its completed pair in the log.
