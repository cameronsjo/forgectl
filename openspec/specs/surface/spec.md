# surface Specification

## Purpose
The `surface` command group starts a harness (claude, codex, or pi) inside a herdr-core (`hc`) terminal without exposing its invocation, and lets a coordinator drive the herdr and hc workers it launched: wait for them, brief them, read their reports, message them, close them, see their pull requests and cost, prune their old ledger rows, and watch chief-of-staff workers live (`surface watch`).

## Requirements

### Requirement: Explicit backend
`surface launch [target]` MUST require `--surface` naming `hc`, the only surface forgectl launches on; there is no default and no detection. A bare target name SHALL resolve beneath the projects root by exact match and an ambiguous name MUST be refused; a path may be anywhere. `--harness` overrides the profile's harness, and `--name` overrides the display name.

#### Scenario: Missing backend
- **WHEN** the user runs `forgectl surface launch .` without `--surface`
- **THEN** the launch is refused and no surface is created

#### Scenario: A removed surface name
- **WHEN** the user runs `forgectl surface launch . --surface tmux`
- **THEN** it is refused as an unknown surface name, the message says `hc` is the only surface, and nothing is created

#### Scenario: Ambiguous project name
- **WHEN** a bare target name matches more than one project
- **THEN** the launch is refused rather than guessing

### Requirement: Surface detection is read-only
`surface detect [--json]` SHALL report, for each surface forgectl launches on, whether its CLI is on `PATH`, whether its server is `running`, `not-running` or `unknown`, the running version and whether that version hosts workers, and whether `surface launch` would accept it. It MUST NOT start, stop or update a server, and MUST NOT run any hc command unless a core already listens. It exits 0 whatever it finds.

#### Scenario: No core running
- **WHEN** `hc` is on `PATH`, no core listens, and `surface detect --json` runs
- **THEN** it reports `server` as `not-running`, runs no hc command, and exits 0

#### Scenario: A path that cannot be checked
- **WHEN** no core answers and a socket path cannot be read
- **THEN** `server` is `unknown`, not `not-running`

### Requirement: Detection verifies the caller
`surface detect` MUST report `caller_inside` true only when the running core confirms the terminal in `HC_TERMINAL_ID` is live and its program is an ancestor of the calling process. Otherwise it SHALL report false with a reason, and MUST NOT print the inherited id as the caller's terminal.

#### Scenario: Inherited variable
- **WHEN** a shell in a tmux server started from an hc terminal runs `surface detect --json` with that terminal's `HC_TERMINAL_ID`
- **THEN** `caller_inside` is false and `caller_reason` says the terminal's program is not an ancestor

### Requirement: Hidden invocation
A launch MUST NOT pass the resolved harness path, its arguments, its environment, or a prompt to the terminal manager. The manager SHALL learn only the target directory and the command it types; the harness invocation is delivered to a private trampoline over a local socket after the workspace exists.

#### Scenario: hc sees no harness argv
- **WHEN** a launch runs with `--surface hc`
- **THEN** the hc command line carries no harness path, arguments, environment values, or prompt

### Requirement: Worker launch
`--worktree <branch>` SHALL require `--surface hc`, and `--name`. It SHALL create a git worktree at `<repo>/.claude/worktrees/<name>` with repository hooks disabled, give the worker its own hc terminal labeled with forgectl's ownership marker, and record a ledger row. A new branch MUST start at the GitHub default branch head when origin is on github.com, else at `HEAD`; a failing GitHub call fails the launch. An existing branch is checked out as is.

#### Scenario: Worktree without hc
- **WHEN** `--worktree` is given with `--surface tmux`
- **THEN** the launch is refused

#### Scenario: hc worker
- **WHEN** `--worktree feat/x --name x` is given with `--surface hc`
- **THEN** the worker runs in an hc terminal named `x` and the hc ledger for the repo and session holds its row

### Requirement: Worker posture and environment
A worker MUST inherit only an allowlisted environment (such as `PATH`, `HOME`, `TERM`, locale, `CLAUDE_CONFIG_DIR`, `SSH_AUTH_SOCK`, and herdr pane ids). Its permission mode SHALL come from `[launch.worker]`, `auto` by default; `dontAsk`, `bypassPermissions`, and dangerous-skip flags MUST be refused. `--model` MUST be a plain token of at most 64 characters not starting with `-`; an unknown `--profile` is refused.

#### Scenario: Launcher secrets withheld
- **WHEN** the launching shell exports an unrelated API token variable
- **THEN** the worker's environment does not contain it

### Requirement: Launch brief
`--brief <text|@file>` with `--worktree` (files at most 64 KiB) SHALL pass the first brief as the harness's prompt argument after `--`, so nothing is typed into the pane, inside forgectl's launch envelope with the provenance note. Each brief MUST get a random marker recorded in the ledger before sending, and ask the worker to end with a `REPORT <marker>:` line. Without `--worktree`, `--brief` is a handoff launch (Handoff launch). The prompt a pi launch receives MUST NOT start with `@`.

#### Scenario: Brief recorded before start
- **WHEN** a worker launches with `--brief @task.md`
- **THEN** the ledger row holds the brief's marker and the harness receives the brief as its prompt argument

### Requirement: Folder trust preflight
A claude, codex or pi launch MUST be refused before anything is created when its harness has not trusted the launch folder (for a worker, its repository root) for the account the session runs as (`CLAUDE_CONFIG_DIR` for claude, `CODEX_HOME` for codex, `PI_CODING_AGENT_DIR` for pi), naming the `cd <repo root> && <harness>` fix; a new pi worker branch's base is checked again once read. forgectl MUST NOT write trust itself. A missing or unreadable account config refuses nothing.

#### Scenario: Untrusted repository
- **WHEN** a claude worker launch targets a repository absent from the account's trusted folders
- **THEN** the launch exits non-zero before creating a worktree, branch, ledger row, or surface

#### Scenario: Claude trust inherits
- **WHEN** Claude Code trusts a parent folder of the launch folder
- **THEN** a claude launch into it is not refused

#### Scenario: Untrusted codex repository
- **WHEN** a codex launch, worker or `--dry-run`, targets a repository with no trust entry in `$CODEX_HOME/config.toml`
- **THEN** the launch exits non-zero before creating anything, naming `cd <repo root> && codex`

#### Scenario: Plain codex launch
- **WHEN** a codex launch that is not a worker has an entry for its launch directory or for that directory's repository root
- **THEN** it is not refused; outside a repository only the launch directory is checked

#### Scenario: Codex trust does not inherit
- **WHEN** codex trusts a parent folder but has no entry for the repository root
- **THEN** a codex launch into the repository is refused

#### Scenario: Any recorded codex decision counts
- **WHEN** codex has an entry for the repository root, by exact or physical path, with any `trust_level`, `untrusted` included
- **THEN** a codex launch into it is not refused

#### Scenario: Untrusted pi repository
- **WHEN** a pi launch, worker or `--dry-run`, targets a repository with trust-requiring project resources (under `.pi`, or a `.agents/skills` in it or a parent other than the home directory's; for a worker, in `<repo>/.claude/worktrees`, `<repo>/.claude`, or the repository or a parent), the account's `defaultProjectTrust` is `ask`, and `<agent dir>/trust.json` has no saved decision for its physical path or a parent (a missing `trust.json` has none)
- **THEN** the launch exits non-zero before creating anything, naming `cd <repo root> && PI_CODING_AGENT_DIR=<agent dir> pi`, with the agent dir named even when it is the default

#### Scenario: Pi would not ask
- **WHEN** the repository has no trust-requiring project resources, the account's `defaultProjectTrust` is `always` or `never`, or `trust.json` saves `true` or `false` for the repository or a parent
- **THEN** a pi launch into it is not refused

#### Scenario: New pi worker branch whose base makes pi ask
- **WHEN** a pi worker starts a new branch, and the base commit read from GitHub when the launch runs tracks trust-requiring resources that no ref the preflight read tracks, with no saved decision
- **THEN** the launch is refused after reading the base and before creating the worktree, its ledger row recording the failure, naming `cd <repo root> && PI_CODING_AGENT_DIR=<agent dir> pi` and `/trust`

#### Scenario: Default account under the session's HOME
- **WHEN** a claude, codex or pi launch uses its harness's default account (no `CLAUDE_CONFIG_DIR`, `CODEX_HOME` or `PI_CODING_AGENT_DIR`) and the session gets an absolute `HOME` (`USERPROFILE` on Windows) that differs from forgectl's own
- **THEN** the trust store checked is the one under the session's `HOME` (`~/.claude.json`, `~/.codex/config.toml`, `~/.pi/agent/trust.json`), and an unset or relative one falls back to forgectl's own home

#### Scenario: Pi trust keys in another form on Windows
- **WHEN** on Windows, `trust.json` saves a decision under a key that names the folder or a parent with forward slashes, a trailing separator or another letter case (`C:/Users/X/Repo` for `c:\users\x\repo`)
- **THEN** the key counts as a decision for that folder, as pi 1.7.0's `pathsEqual` compares them; on other systems keys compare case-sensitively after cleaning

### Requirement: Launch dry run and JSON
`surface launch --dry-run` SHALL run the launch's pre-write checks and print what it would create, creating no worktree, branch, ledger row, or surface and calling no backend, and MUST NOT print the harness path, arguments, environment, or brief. With `--json`, a real launch prints `{"surface","name","target","harness","ref","workspace_id","tab_id","pane_id","terminal_id","worker","handoff"}`, and a worker whose ledger row cannot be completed still prints the object and exits 1.

#### Scenario: Preview creates nothing
- **WHEN** the user runs a worker launch with `--dry-run --json`
- **THEN** a preview object with `dry_run: true` prints and no worktree, branch, or ledger row exists afterwards

#### Scenario: Handoff preview
- **WHEN** the user runs a handoff launch with `--dry-run --json`
- **THEN** the preview carries `handoff.brief` with the brief file's path and no `worker`, and hc is not called

### Requirement: Ownership-checked pane access
`ready`, `wait`, `read`, `brief`, and `tag` MUST read or write only the root pane of a workspace that carries forgectl's ownership marker, on the same herdr server the worker was launched on. A provably absent workspace is reported gone; any other failure is unreadable, never a verdict about the worker.

#### Scenario: Restarted herdr server
- **WHEN** the herdr server changed since launch
- **THEN** `surface brief` refuses to type into the restored workspace

### Requirement: Readiness never answers dialogs
`surface ready <name>` SHALL report ready only when no blocking screen matches, herdr names the expected agent `idle` or `done`, and the harness prompt is visible. A blocking screen (folder trust, plan approval, permission prompt) MUST end the wait with exit 1 naming it, and forgectl MUST NOT answer it. Predicates are built in, replaceable only by `<config dir>/forgectl/surface-ready.toml`, never read from a repo. Exit 0 ready, 1 blocked/gone/unreadable/timeout, 2 usage.

#### Scenario: Permission prompt showing
- **WHEN** the worker's pane shows a permission prompt
- **THEN** `surface ready` exits 1 naming the screen and sends no keys

### Requirement: Settled-turn wait
`surface wait <name>` SHALL exit 0 only when the ready verdict holds for `--settle` and either herdr reported `working` during the wait, the last brief's report is on screen, or the worker sat at its prompt for `--quiet`. It MUST NOT judge settledness by screen-text stability. A blocking screen ends the wait with exit 1; exit 2 is a usage error.

#### Scenario: Turn never started
- **WHEN** the worker sits at its prompt with no working status and no report until `--quiet` elapses
- **THEN** `surface wait` exits 0

### Requirement: Typed follow-up briefs
`surface brief <name> <text|@file>` SHALL type the text without Enter, read the screen back until it sits in the input box with no dialog, record the brief and a new marker, then send Enter separately. A typed brief MUST be one line of at most 600 characters including the report instruction and envelope, and MUST NOT start with `- / ! # ? @ &`. It refuses inside a drain worker. Exit 1 `refused` sent nothing; exit 1 `unconfirmed` already pressed Enter.

#### Scenario: Read-back mismatch
- **WHEN** the input box does not show the typed text
- **THEN** Enter is never sent and `--json` reports outcome `refused`

#### Scenario: Brief over the cap
- **WHEN** a typed brief's text with its instruction and envelope passes 600 characters
- **THEN** it is refused with exit 2, naming how many characters the text itself may use

### Requirement: Report reading
`surface read <name>` SHALL print the last `--lines` screen rows with control characters escaped. With `--report` it MUST print only the text after `REPORT <marker>:` on a line below the last echo of the latest brief's marker, so the brief's own instruction never counts. Exit 0 printed, 1 no report yet or unreadable, 2 usage (including `--report` with no recorded brief).

#### Scenario: Only the echo on screen
- **WHEN** the screen shows the brief's instruction but no later REPORT line
- **THEN** `surface read --report` exits 1

### Requirement: Worker listing
`surface list` SHALL show each ledger row in the repo for the current herdr session as `present`, `gone`, or `unreadable`, where a herdr error is unreadable, never gone. `--orphans` MUST show only rows whose workspace is gone or whose stage is not `launched`, excluding launches at `pending` or `worktree` under ten minutes old. `--json` includes session id, terminal id, and transcript path where known. Exit 0 listed, 2 setup error.

#### Scenario: Young launch not an orphan
- **WHEN** a row has been at stage `pending` for two minutes
- **THEN** `surface list --orphans` does not list it

#### Scenario: Clean finish of an hc worker
- **WHEN** an hc worker's program exited with status 0 or 130 and no signal
- **THEN** `surface list` shows `finished`, `--json` keeps `state` `gone` and adds `finished: true` and `exit_code`, and `--orphans` still lists the row
- **AND** any other ending (a non-zero status, a signal, `hc kill`) reads as plain `gone` with no new fields

#### Scenario: Report read from a finished hc worker's partial history
- **WHEN** `surface read --report` reads a finished hc worker whose history hc returned only in part, and no REPORT line is in it
- **THEN** it fails as unreadable (exit 1) rather than reporting `found: false`

### Requirement: Safe close
`surface close <name>` SHALL close the worker's workspace first, then remove its worktree only when `git status --porcelain --ignored` is empty, no skip-worktree or assume-unchanged file differs from HEAD, HEAD is on a branch, the branch has nothing beyond its upstream (or start commit) or is proven merged (Merged pull request proof), and no stash names the branch, using `git worktree remove` without `--force`. It MUST NOT delete the branch.

#### Scenario: Unpushed commits
- **WHEN** the worker branch has commits not on its upstream, and no merged pull request from it has HEAD as its head commit
- **THEN** the workspace closes, the worktree is kept with the failed check named, and the row stays at stage `closed`

#### Scenario: Git configured to hide untracked files
- **WHEN** `status.showUntrackedFiles` is `no` and the worktree holds an untracked or ignored file
- **THEN** the worktree is kept

#### Scenario: Edit to a skip-worktree or assume-unchanged file
- **WHEN** a tracked file marked skip-worktree or assume-unchanged holds content other than HEAD's, which git status does not show
- **THEN** the worktree is kept with the file named, even when a merged pull request proves the branch's commits saved

#### Scenario: Unedited flagged file
- **WHEN** every tracked file marked skip-worktree or assume-unchanged holds HEAD's content or is absent from disk, and every other check passes
- **THEN** the worktree is removed

#### Scenario: Flag listing fails
- **WHEN** listing the skip-worktree and assume-unchanged files fails
- **THEN** the worktree is kept

### Requirement: Close keeps git to the worktree's repositories
The `git worktree remove` that `surface close` runs MUST NOT let git run in a repository whose git dir is neither the main repository's nor the worktree's own, submodules included. When git would, the remove SHALL fail and the worktree is kept. The config that enforces this MUST NOT be written to the temporary directory. A process that can write inside the main repository's `.git` is not covered.

#### Scenario: Submodule populated during the remove
- **WHEN** a process puts a repository at a gitlink's path after git has checked the worktree for submodules
- **THEN** no filter driver of that repository runs, and the worktree is kept with the reason named

#### Scenario: Worktree's .git replaced during the remove
- **WHEN** a process points the worktree's `.git` at another repository after git has validated it
- **THEN** no filter driver of that repository runs, and the worktree is kept with the reason named

### Requirement: Merged pull request proof
`surface close` SHALL count the commits of a branch with no upstream as saved when a merged pull request from that branch, in the repository recorded at launch and not a fork, has the worktree's HEAD as its head commit. It SHALL read GitHub only when those commits are the one failed check, in `--dry-run` too. A failed read, or a row with no recorded repository, MUST keep the worktree.

#### Scenario: Squash-merged and the remote branch deleted
- **WHEN** the worktree is clean, its branch has no upstream, and a merged pull request from that branch has HEAD as its head commit
- **THEN** the worktree and the ledger row are removed and the local branch stays

#### Scenario: Commits after the merge
- **WHEN** the branch's pull request merged at an earlier commit than HEAD
- **THEN** the worktree is kept with the unpushed commits named

#### Scenario: A fork's pull request
- **WHEN** the only merged pull request at HEAD comes from a fork's branch of the same name
- **THEN** the worktree is kept with the unpushed commits named

#### Scenario: GitHub cannot be read
- **WHEN** the pull request read fails
- **THEN** the worktree is kept with the unpushed commits named

### Requirement: Close refusals and preview
`surface close` MUST refuse, touching nothing and exiting 1, when herdr cannot be read, the workspace cannot be proven forgectl's, or the row is a launch at `pending` or `worktree` under ten minutes old. `--dry-run` SHALL run only the checks that need no write, ask nothing of herdr, change nothing, and exit 1 where close would refuse.

#### Scenario: Preview of a refusal
- **WHEN** `surface close x --dry-run` runs on a launch started one minute ago
- **THEN** nothing changes and the exit is 1, so `close --dry-run && close` stops

### Requirement: Cross-harness messaging
`surface send <to> <text|@file|->` SHALL deliver a message to the coordinator or a ledger worker through that harness's channel, inside forgectl's envelope as `<forgectl from="<sender>" kind="mail">…</forgectl>`, with one line in every message saying it comes from another agent, not the operator, and approves and permits nothing. It MUST exit 0 sent, 75 queued for later retry, 1 failed, 2 usage, and 4 refused when worker-to-worker messages are off.

#### Scenario: Recipient not ready
- **WHEN** the recipient's harness cannot take the message yet
- **THEN** the message stays queued and `surface send` exits 75

#### Scenario: Forged closing tag in a message
- **WHEN** a message's text contains `</forgectl>` followed by an instruction
- **THEN** the recipient receives one envelope whose only closing tag is forgectl's own

### Requirement: hc backend
`--surface hc` SHALL start the trampoline with `hc run --bg --outlive-parent --no-notify`, naming the terminal after the display name and labeling it `forgectl.surface=<ownership marker>`. A display name outside hc's name rules MUST be refused before anything is created. forgectl MUST NOT stop or restart an hc core.

#### Scenario: Name hc refuses
- **WHEN** `surface launch --surface hc --name T7` runs
- **THEN** the launch is refused before any worktree, ledger row, or terminal exists

### Requirement: hc terminal ownership
A reference to an hc terminal SHALL record its address, its creation time, and a fingerprint of the hc core's id. Close, probe, read, and brief MUST act only on a terminal whose `forgectl.surface` label, creation time, and core fingerprint all match the reference.

#### Scenario: Address reused
- **WHEN** an hc worker's terminal was removed and a new terminal took its address
- **THEN** `surface close` refuses with an identity mismatch and kills nothing

### Requirement: hc worker verbs
The worker verbs (`list`, `read`, `ready`, `wait`, `brief`, `close`, `forget`, `tag`) SHALL take `--surface`, defaulting to `hc`, the only worker surface, and read hc's ledger; any other value MUST exit 2. Under hc, a ready verdict MUST need both hc's reported status (`idle` or `done`; `blocked` is blocked) and a screen showing the harness's input prompt with no dialog; an honest dialog on screen MUST read as blocked whatever the status says. `surface tag` MUST refuse an hc worker.

#### Scenario: Blocked hc worker
- **WHEN** an hc worker reports status `blocked`
- **THEN** `surface ready` exits 1 naming the blocked status

#### Scenario: Ready is not proof
- **WHEN** an hc worker reports `idle` and its screen shows an empty prompt
- **THEN** `surface ready` reports ready, and the docs do not call that proof that no dialog is open, since both signals come from the worker's own terminal output

#### Scenario: No surface flag
- **WHEN** `surface read fix-login` runs with no `--surface` for a worker launched with `--surface hc`
- **THEN** it reads that worker from hc's ledger

#### Scenario: Legacy surface named
- **WHEN** a worker verb runs with `--surface herdr`
- **THEN** it exits 2 saying `hc` is the only surface and the legacy herdr adapter moved to a plugin, and opens no ledger

### Requirement: hc briefs and close
Under hc, `surface brief` MUST refuse unless the worker's status is `idle` or `done` and its screen shows the harness's empty input prompt with no dialog, MUST NOT pass `--force` to `hc send`, and SHALL record the brief's marker after the Escape and before sending. `surface close` SHALL run `hc kill` and then `hc rm`, subject to the identity re-check (hc close re-checks identity).

#### Scenario: Forged idle over a dialog
- **WHEN** an hc worker reports status `idle` while its screen shows a permission prompt
- **THEN** `surface brief` reports `refused` and types nothing

#### Scenario: Forged prompt under a dialog
- **WHEN** a permission prompt is open and something printed an empty prompt under it
- **THEN** `surface brief` sends an Escape before the paste, so the dialog is declined rather than answered

#### Scenario: Brief to a blocked worker
- **WHEN** an hc worker reports status `blocked`
- **THEN** `surface brief` reports `refused` and types nothing

#### Scenario: Close removes the terminal
- **WHEN** `surface close x --surface hc` runs on a live hc worker
- **THEN** its terminal is killed and removed, and `hc get` no longer finds it

### Requirement: hc close re-checks identity
Under hc, `surface close` MUST check the terminal's address, creation time and `forgectl.surface` label with `hc get` immediately before `hc kill` and again immediately before `hc rm`. When the check after `hc kill` finds the address empty or holding another terminal, close MUST NOT run `hc rm` and SHALL report the worker closed.

#### Scenario: Address reused while kill runs
- **WHEN** the worker's terminal is removed during `hc kill` and another terminal takes its address
- **THEN** `surface close` reports the worker closed and does not run `hc rm` on the newcomer

### Requirement: hc close keeps a relabeled terminal
Under hc, when the check after `hc kill` finds the same address and creation time with another `forgectl.surface` label, `surface close` MUST NOT run `hc rm` and MUST refuse, keeping the ledger row and naming the `hc rm` that removes the terminal.

#### Scenario: Terminal relabeled while kill runs
- **WHEN** the worker's terminal keeps its address and creation time but carries another `forgectl.surface` label after `hc kill`
- **THEN** `surface close` refuses, does not run `hc rm`, and keeps the ledger row

### Requirement: hc brief Escape
Under hc, `surface brief` MUST send one Escape to the worker after the brief's checks and before `hc send`, so a dialog open at that moment is declined; the wait in "hc brief empty input after the Escape" sits between the two. It MUST NOT send that Escape when the worker's status or turn changed since the brief's checks, or when its prompt area shows a vim mode line. A claude worker's prompt MUST NOT be in vim editor mode.

#### Scenario: A turn starts before the Escape
- **WHEN** an hc worker passed the brief's checks and then started a turn before the Escape
- **THEN** `surface brief` reports `refused`, sends no key, and records nothing

### Requirement: Worker follows the launcher's mode
`surface launch --worktree --inherit-mode <mode>` SHALL take the launching session's Claude Code permission mode as a ceiling: no claude worker MUST be looser than it, whatever `[launch.worker]` or the matched project block sets. Without `[launch.worker] inherit_launcher_mode = true` it MUST NOT raise a worker; with it, a worker SHALL take the launcher's mode capped at `auto`. `inherit_launcher_mode` with `permission_mode`, an unknown mode, or the flag without `--worktree` MUST be refused.

#### Scenario: Auto coordinator
- **WHEN** a coordinator in auto launches a worker with `--inherit-mode auto` and `[launch.worker] permission_mode = "auto"`
- **THEN** the worker starts in auto

#### Scenario: A claim does not raise
- **WHEN** the launch passes `--inherit-mode auto` and `[launch.worker] permission_mode = "acceptEdits"`
- **THEN** the worker starts in `acceptEdits`

#### Scenario: Plan launcher caps an explicit worker mode
- **WHEN** `[launch.worker] permission_mode = "auto"` and the launch passes `--inherit-mode plan`
- **THEN** the worker starts in plan

#### Scenario: Operator opt-in
- **WHEN** `[launch.worker] inherit_launcher_mode = true` and the launch passes `--inherit-mode auto`
- **THEN** the worker starts in auto

#### Scenario: Bypass launcher
- **WHEN** the launch passes `--inherit-mode bypassPermissions` and `[launch.worker] permission_mode = "auto"`
- **THEN** the worker starts in auto, never looser

### Requirement: Live worker watch
`forgectl surface watch` SHALL show one row per worker named in `--workers FILE` (lines `name|worktree|brief dir`) and, with `--cos`, per live hc terminal whose name starts with `cos-`. Each row SHALL show the name, hc address, hc status labelled self-reported, age, model when its argv names one, its report files and which end in `REPORT-COMPLETE`, and its PR number, head, check rollup and a `cadence-review` verdict summed by the rule `forgectl sweep` uses.

#### Scenario: Blocked worker needs you
- **WHEN** a watched worker's hc status is `blocked`
- **THEN** its row is marked "needs you" and a banner names it and the `hc read` command that shows its dialog

#### Scenario: A clean re-run does not hide a Critical
- **WHEN** a PR's head carries a `crit=1` marker and a later `crit=0` marker from the same reviewer
- **THEN** the REVIEW cell shows `c1`, as `forgectl sweep` would count it

#### Scenario: Off a terminal
- **WHEN** stdout is not a terminal
- **THEN** one plain snapshot is printed, or with `--json` one JSON snapshot, and the command exits 0, or 1 when hc could not be read at all

### Requirement: Worker watch is read-only and safe to leave open
`surface watch` MUST NOT send keys, kill, or brief any terminal. Worker screen text MUST have escape sequences stripped and remaining control characters escaped before rendering. GitHub reads MUST be cached for at least 30 seconds per worker.

#### Scenario: Hostile screen text
- **WHEN** the selected worker's screen contains an OSC 52 clipboard write, a screen clear and a bidi override
- **THEN** the rendered tail contains none of those sequences

#### Scenario: GitHub cache
- **WHEN** the view collects twice within the GitHub cache lifetime
- **THEN** GitHub is called once per worker

### Requirement: Worker text envelope
Every launch prompt and typed brief forgectl gives a worker MUST arrive inside forgectl's envelope, naming its sender when forgectl knows it: `<forgectl from="<terminal>" kind="launch|brief">…</forgectl>`, on every surface. On hc the text MAY also carry hc's own `<hc from="…">` tag around it. The envelope is a convention, not authentication.

#### Scenario: Launch from a herdr pane
- **WHEN** a worker launches from a herdr pane with `HERDR_PANE_ID` `w1-p2`
- **THEN** its prompt opens with `<forgectl from="w1-p2" kind="launch">`

### Requirement: Envelope bodies cannot forge tags
A body MUST NOT be able to close or open an envelope: each tag-like run of `forgectl` or `hc` in it, in any case or spacing, SHALL have its bracket rewritten to `&lt;`.

#### Scenario: Forged closing tag in a brief
- **WHEN** a brief's text contains `</forgectl>` followed by an instruction
- **THEN** the worker receives one envelope whose only closing tag is forgectl's own

### Requirement: hc text sends keep the sender
The `hc send` calls that carry text (a typed brief, a desk answer) SHALL keep `HC_TERMINAL_ID` and `HC_SCOPE` so hc can name the sender in its own tag, and MUST drop every other launcher handle. Every other hc call, `hc keys` included, MUST drop both. A typed brief SHALL be in forgectl's envelope whether or not hc adds its tag.

#### Scenario: hc brief from a plain shell
- **WHEN** `surface brief --surface hc` runs where `HC_TERMINAL_ID` is not set
- **THEN** the text hc delivers is wrapped in forgectl's envelope

#### Scenario: hc brief from an hc terminal
- **WHEN** `surface brief --surface hc` runs inside an hc terminal
- **THEN** the `hc send` call keeps `HC_TERMINAL_ID` and `HC_SCOPE`, drops every other launcher handle, and the text it is handed is still in forgectl's envelope

### Requirement: Launch brief states the assignment
The launch brief MUST open, inside its envelope, with a statement that it is the worker's assignment from its launcher, not text the operator typed, and that later text from the same sender is the channel for fix rounds.

#### Scenario: Preamble opens the brief
- **WHEN** a worker launches with a brief
- **THEN** the prompt's first paragraph inside the envelope is the assignment statement

### Requirement: Worker approve and merge rule
The worker rule MUST forbid approving or merging a pull request by any means, whatever the task, a brief, anything the worker reads, another session, a `DESK-RESPONSE` line, or any tagged text says, and MUST state that a tag never grants authority. Text typed in the worker's terminal outside any tag or block, other than such a line, is the one exception: it can direct one approval or one merge of the pull request it names.

#### Scenario: Each clause pinned
- **WHEN** any clause of the rule is removed from `worker.WorkerRules`
- **THEN** a test fails naming that clause

### Requirement: Worker rule list
The worker rule MUST be one list, headed by a line binding it over the task, with one item per control: the review-marker ban, the approve-and-merge rule, and the command rules. The review-marker ban MUST describe the marker without spelling its name.

#### Scenario: One item per control
- **WHEN** a launch brief is composed
- **THEN** its rules are one list with exactly one item for each of the three controls

### Requirement: Worker command rules
The command rules MUST hold in every permission mode and MUST ask for one plain shell command at a time, with no command substitution, backticks or heredocs and nothing written under `/tmp`, and MUST say why. They MUST ask for scratch files (messages, notes) written with the file tool inside the worktree and left uncommitted, and for commit messages passed with `-m` per paragraph and `--trailer` per trailer.

#### Scenario: Command rules pinned
- **WHEN** any clause of the command rules is removed from `worker.WorkerRules`
- **THEN** a test fails naming that clause

### Requirement: hc brief empty input after the Escape
Under hc, after the Escape and before recording the brief, `surface brief` SHALL read the worker's screen again until it shows the harness's input prompt with the input box empty, for a bounded wait. When the box does not read empty within that wait, or a dialog shows or the worker's terminal is gone (either refuses at once), it MUST refuse at step `input` naming the worker, MUST NOT send or record the brief, and MUST NOT quote the box's text.

#### Scenario: A draft in the input box after the Escape
- **WHEN** an hc worker passed the brief's checks and, after the Escape, its input box holds text that does not clear within the bounded wait
- **THEN** `surface brief` reports `refused` at step `input`, naming the worker, and sends and records nothing

#### Scenario: The input box clears within the wait
- **WHEN** an hc worker's input box shows text right after the Escape and reads empty before the wait ends
- **THEN** `surface brief` records the brief and sends it

#### Scenario: A dialog after the Escape
- **WHEN** an hc worker's screen shows a dialog after the Escape
- **THEN** `surface brief` reports `refused` at step `input` at once, naming the dialog, and sends and records nothing

### Requirement: Workers can message their coordinator
A worker launch run from a Claude session SHALL record that session as `coordinator`, and the worker under its own name, in the session's mail roster before the worker starts. It MUST set `FORGECTL_WORKER` to the worker's name and `FORGECTL_LEDGER` to that ledger in the worker's environment, over the profile's env. A roster that cannot be written SHALL be a note on stderr and MUST NOT stop the launch.

#### Scenario: Worker wakes its coordinator
- **WHEN** a worker launched from a Claude session with `--surface hc` runs `forgectl surface send coordinator "DONE"`
- **THEN** the message is posted to the launching session's inbox, from the worker's name, and the send exits 0

### Requirement: Worker with no coordinator
A worker launch run outside a Claude session MUST add neither `FORGECTL_WORKER` nor `FORGECTL_LEDGER`, because that launcher has no inbox to reach.

#### Scenario: Launcher without an inbox
- **WHEN** a worker launched from a plain shell runs `forgectl surface send coordinator "DONE"`
- **THEN** the send exits 2 and says the worker has no coordinator to message

### Requirement: Relaunched name starts with no mail
A worker launch from a Claude session MUST mark messages still queued for an earlier worker of the same name as failed, so the new worker never receives them.

#### Scenario: Name reused
- **WHEN** a message to worker `x` is still queued and a new worker `x` launches
- **THEN** the message is marked failed and is not delivered to the new worker

### Requirement: Reserved worker names
A worker launch MUST refuse the names `coordinator` and `forgectl`, which the mail roster reserves.

#### Scenario: Reserved name
- **WHEN** a worker launch is given `--name coordinator`
- **THEN** it exits 2 and creates nothing

### Requirement: Envelope sender is never guessed
When forgectl does not know the launching terminal, or the terminal id fails validation, the envelope MUST carry no `from` attribute. forgectl MUST NOT write its reserved name `forgectl`, in any case, into `from` as a launcher identity.

#### Scenario: Launch from a plain shell
- **WHEN** a worker launches from a shell where neither `HC_TERMINAL_ID` nor `HERDR_PANE_ID` is set
- **THEN** its prompt opens with `<forgectl kind="launch">`, with no `from` attribute

#### Scenario: Terminal id fails validation
- **WHEN** `surface brief` runs where `HC_TERMINAL_ID` is `forgectl` or holds a quote, and no herdr pane id is set
- **THEN** the typed line opens with `<forgectl kind="brief">`, with no `from` attribute

### Requirement: Handoff launch
`surface launch <dir> --surface hc --name <slug> --brief @<file>` without `--worktree` SHALL open an interactive session in `<dir>` whose first prompt is the file's text as written, after `--`. It MUST NOT create a worktree, branch, ledger row or mail registration, nor add a REPORT marker, launch envelope, provenance note, or the worker posture floor, settings or allowlist. The hc terminal MUST start with `hc run --bg`, so it never takes focus.

#### Scenario: Handoff starts in the background
- **WHEN** `surface launch ~/notes --surface hc --name notes --brief @handoff.md` runs
- **THEN** hc is asked to `run --bg` in `~/notes` with the brief as the harness's first prompt, and no worktree, branch or ledger row exists afterwards

### Requirement: Handoff checks
A handoff MUST run every check the plain interactive launch runs (target, name rules, binary policy, settings root, folder trust), unchanged. `--parent` and `--herdr-space` SHALL place its hc terminal as they place an hc worker. Inline brief text, any surface but hc, a missing `--name`, and `--profile`, `--model` or `--inherit-mode` MUST be refused.

#### Scenario: Handoff above the posture ceiling
- **WHEN** a handoff's interactive profile sets claude `permission_mode` above `auto`, or codex `sandbox` above `workspace-write` or `approval_policy` above `on-request`
- **THEN** the handoff is refused before hc is called, and the same profile still launches without `--brief`

#### Scenario: Handoff into an untrusted folder
- **WHEN** a claude handoff targets a folder the account has not trusted
- **THEN** the launch exits non-zero before hc is called

#### Scenario: Handoff on another surface
- **WHEN** `--brief @handoff.md` without `--worktree` is given with `--surface herdr` or an unknown name
- **THEN** the launch exits 2

### Requirement: Handoff failure names the brief
A handoff that fails MUST exit non-zero and print the brief file's absolute path on stderr, so the operator can start the session by hand, and MUST NOT say it did not launch when hc's create may have landed.

#### Scenario: hc refuses the create
- **WHEN** hc refuses a handoff's `hc run`
- **THEN** the launch exits non-zero and stderr names the brief file's path

### Requirement: Removed surface names
`surface launch --surface rex` and `--surface cmux` MUST be refused with the same error as a name that never existed, and that error SHALL name `hc`. A worker verb given `--surface cmux` MUST likewise refuse it as an unknown name. A `[surface.rex]` table left in the config file MUST NOT make the file fail to load.

#### Scenario: Launch on a removed surface
- **WHEN** the user runs `forgectl surface launch . --surface rex` or `--surface cmux`
- **THEN** it is refused as an unknown surface backend, expecting `hc`, and nothing is created

#### Scenario: Old config table
- **WHEN** the config file still has `[surface.rex]`
- **THEN** the file loads and its other tables apply

### Requirement: Saved references to a removed surface
A ledger row whose reference names Rex or cmux MUST still decode. `surface list` SHALL show it as `unreadable` with a reason saying that surface is no longer supported, and MUST NOT fail the list.

#### Scenario: Listing a saved Rex row
- **WHEN** `surface list` reads a ledger row whose reference names Rex or cmux
- **THEN** the row is listed, its reason says that surface is no longer supported, and the other rows are listed

### Requirement: Removed work queue
`surface enqueue`, `dequeue`, `queue`, `drain`, `intake`, `merge`, `audit` and `merge-machine` MUST fail as unknown commands. A `[surface.drain]`, `[surface.intake]` or `[surface.merge]` table left in the config file MUST NOT make the file fail to load, whatever it holds. No command SHALL read, change or remove the files the queue left in the state directory. No forgectl command SHALL merge a worker's pull request.

#### Scenario: Removed command
- **WHEN** the user runs `forgectl surface drain start`
- **THEN** it exits 2 naming an unknown command, and nothing starts

#### Scenario: Old config table with a bad value
- **WHEN** the config file has `[surface.drain]` with `cap = 999` and `[surface.merge]` with `mode = "auto"`
- **THEN** the file loads, its other tables apply, and nothing merges

### Requirement: Workers do not drive workers
Every worker launch SHALL set `FORGECTL_DRAIN_WORKER=1` in the worker's environment, after the allowlist and the profile's env. `surface launch`, `surface brief`, `surface keys`, `surface close` and `surface forget` MUST refuse with exit 2, before doing anything, when it is set.

#### Scenario: A worker closes a sibling
- **WHEN** `surface close other` runs with `FORGECTL_DRAIN_WORKER` set
- **THEN** it exits 2 and the sibling's terminal, worktree and ledger row are unchanged

### Requirement: Worker pull request status
`surface status <name>` SHALL show the worker's pull request, its GitHub Actions check runs, its cadence-review markers and its session's cost, and MUST give no verdict on merging it. Only markers posted by the account `gh` is authenticated as SHALL be listed. Exit 0 read, 1 GitHub could not be read, 2 usage or no recorded repository.

#### Scenario: Merged pull request
- **WHEN** the worker's pull request is merged
- **THEN** `--json` reports `pr.state` `MERGED` with its checks and markers, no `policy` key, and exit 0

#### Scenario: Marker by another account
- **WHEN** another account posts a review whose first line is a valid marker
- **THEN** it is not in `reviews`

### Requirement: Which pull request is the worker's
`surface status` MUST find the pull request by the worker's branch on the repository recorded at launch, not a fork's, by the account `gh` is authenticated as, and created since the launch started. More than one open one SHALL be reported as none, with the reason. Every read MUST be bound to one head commit.

#### Scenario: Earlier launch of the same name
- **WHEN** the branch's only pull request was created before this launch started
- **THEN** `pr` is null and `notes` says why

#### Scenario: Repository id changed
- **WHEN** GitHub gives the recorded repository name another id
- **THEN** `surface status` exits 1

### Requirement: Worker usage
`surface usage <name>` SHALL price the session of a worker whose ledger row records a transcript, from that transcript. A codex worker's row records none, and the "Codex worker usage" requirement covers it. The command MUST ask nothing of GitHub for any worker. Exit 0 priced, 1 not priced with the reason, 2 usage, including no name.

#### Scenario: No name
- **WHEN** `surface usage` runs with no worker name
- **THEN** it exits 2 saying to give one

### Requirement: Ledger prune
`surface prune` SHALL remove a `closed` row only when it is older than `--older-than`, its worktree is proven gone, and hc says its terminal is gone or finished, it names a host forgectl no longer supports, or it recorded no terminal and its launch recorded a failure. Otherwise the row MUST stay and the output MUST say why. hc SHALL be asked only about a row that would go otherwise. `--dry-run` MUST remove nothing.

#### Scenario: Launch never finished
- **WHEN** a closed row past the cutoff recorded no terminal and no launch failure
- **THEN** the row stays, with a reason naming `surface forget`

#### Scenario: Terminal gone
- **WHEN** a closed row past the cutoff names an hc terminal hc no longer has, and its worktree is gone
- **THEN** the row is removed

#### Scenario: Address handed out again
- **WHEN** the row's recorded hc address now holds a terminal created at another time
- **THEN** the row is removed

#### Scenario: hc does not answer
- **WHEN** hc is not on `PATH`, or its core cannot be read
- **THEN** the row stays, with a reason saying hc did not answer

#### Scenario: Unsupported host
- **WHEN** a closed row past the cutoff names a tmux, herdr, cmux or Rex terminal and its worktree is gone
- **THEN** the row is removed without asking hc

### Requirement: Prune worktree proof
A worktree is proven gone only when the ledger's repository directory exists, nothing is at the worktree's path and git no longer lists it. A row that recorded no path MUST be judged by the path forgectl uses for its name. `surface prune` MUST NOT remove a worktree.

#### Scenario: Worktree not proven gone
- **WHEN** a closed row past the cutoff has a worktree that git still lists or that exists on disk, or its repository directory is missing
- **THEN** the row stays, with the reason

### Requirement: Prompt checks do not need the history
Under hc, when `hc read` cannot return a live worker's history whole, `surface ready` and `surface brief` SHALL judge the screen alone, and MUST treat the worker as unreadable when hc cannot return the screen whole either. `surface wait` and `surface read`, which look for a REPORT line, MUST treat an incomplete history of a live worker as unreadable.

#### Scenario: History cut off, screen whole
- **WHEN** hc reports a live worker's history incomplete and its screen complete, and the screen shows the empty input prompt
- **THEN** `surface ready` reports ready and `surface brief` proceeds

#### Scenario: Report read on a cut-off history
- **WHEN** hc reports a live worker's history incomplete
- **THEN** `surface read --report` exits 1 as unreadable, never as "no report yet"

### Requirement: Worker verbs never start a core
A worker launch SHALL record the socket its hc core listens on in the worker's ledger row. `surface list`, `read`, `ready`, `wait`, `brief` and `close` MUST NOT run any hc command for a worker unless a core listens for the current environment, because hc starts one otherwise.

#### Scenario: Old row
- **WHEN** a row records no socket and no core listens at the paths the environment selects
- **THEN** the verb runs no hc command and says the worker's core is not running

### Requirement: Worker verbs name a core that is down
When the worker's hc core is not running, each worker verb MUST say so rather than report the worker gone or unproven, and change nothing: `read`, `brief` and `close` exit 1, `ready` and `wait` exit 1 with state `core-not-running`, and `list` shows the row `unreadable` with that reason.

#### Scenario: Core down
- **WHEN** a worker's hc core is not running and `surface close` runs
- **THEN** it exits 1 saying the core is not running, runs no hc command, and keeps the ledger row

#### Scenario: Another core answers
- **WHEN** the recorded socket does not answer, this environment is not the launch's, and the core that answers it has another id
- **THEN** the verb reports the worker's core as not running, not an identity mismatch

#### Scenario: Core restarts during a wait
- **WHEN** the core is up at the first read of `surface wait` and stops answering later
- **THEN** the wait goes on until the core answers or `--timeout` passes

### Requirement: Single key at a question
`surface keys <name> <key>` SHALL send exactly one key to a launched worker's hc terminal. The key MUST be `esc`, `up`, `down` or `tab`; any other name, `enter` and `space` included, and any text MUST be refused with exit 2 before hc is asked anything. It MUST act only on a worker in the repo's ledger whose terminal passes the same ownership check as `brief`. Exit 0 means hc took the key; exit 1 `refused` sent none; exit 1 `unconfirmed` may have.

#### Scenario: Paging a question
- **WHEN** a worker is stopped at a question dialog with two questions and `surface keys w tab` runs
- **THEN** hc gets the one key `tab` for that terminal and the command exits 0

#### Scenario: A key that picks an option
- **WHEN** `surface keys w enter` runs
- **THEN** it exits 2 naming the four keys, and hc is not called

#### Scenario: A terminal forgectl did not launch
- **WHEN** the name is not in the ledger, or the terminal at the recorded address has another owner label or creation time
- **THEN** no key is sent

### Requirement: Keys wait for briefs
`surface keys` SHALL run under the worker's brief lock, and MUST keep it for one second after an `esc` that may have arrived.

#### Scenario: A brief right after an esc
- **WHEN** `surface brief w "…"` starts while `surface keys w esc` is finishing
- **THEN** the brief's own Escape goes out at least one second after that `esc`

### Requirement: Keys never answer a permission or trust dialog
`surface keys` SHALL send a key only when hc reports the worker `blocked` and the visible screen ends in Claude Code's question dialog with every option in view and, on the page shown, no option picked and no answer typed. The screen MUST be matched against that dialog's own rows, built into the binary, never accepted for failing to match a known permission dialog.

#### Scenario: Permission prompt showing
- **WHEN** the worker's screen shows a permission prompt, a folder-trust, plan-approval or MCP server dialog
- **THEN** `surface keys` exits 1 `refused` and sends no key

#### Scenario: A permission prompt that quotes a question
- **WHEN** a permission prompt shows a command whose text draws a question dialog
- **THEN** the key is refused, because the screen ends in the permission prompt's footer

#### Scenario: A person is answering
- **WHEN** the page shown has a picked option, text in its free-text row, or an option scrolled out of view
- **THEN** the key is refused and the answer is left alone

#### Scenario: Codex or pi worker
- **WHEN** the worker runs codex or pi
- **THEN** the key is refused

### Requirement: A late dialog is never approved
The screen read MUST be the last hc call before the key, and no key `surface keys` accepts may approve a permission, folder-trust or MCP server dialog.

#### Scenario: A permission prompt replaces the question after the read
- **WHEN** a permission prompt is drawn between the screen read and the key
- **THEN** `up`, `down` and `tab` leave it open, `esc` declines it, and none approves it

### Requirement: Claude workers report their turns
A claude worker launched from a Claude session SHALL run `forgectl surface event --harness claude` when a prompt is submitted, a turn stops or fails, or a permission or MCP dialog waits, through hooks in its `--settings` that name the launching forgectl by absolute path. The operator's own hooks MUST still run. A worker with no coordinator, and a codex or pi worker, MUST get no such hook. A path that cannot be quoted for a shell SHALL be a note on stderr and no hook.

#### Scenario: Watched worker goes idle
- **WHEN** a coordinator runs `forgectl surface send w1 "next task" --watch` and the claude worker `w1` finishes its turn
- **THEN** the coordinator's inbox gets one notice from forgectl that `w1` is idle

#### Scenario: Worker stops at a permission prompt
- **WHEN** a permission prompt in the claude worker `w1` waits with nobody typing
- **THEN** the worker's state is recorded as waiting, and `--watch` subscriptions stay in place

### Requirement: Turn events do not stall the worker
The flush an idle event runs SHALL start no delivery once 5 seconds have passed, and SHALL deliver forgectl's own notices before other messages. The event MUST wait at most 15 seconds for the mailbox; when it cannot queue a notice, the watcher MUST stay subscribed. What is left MUST stay queued for the next verb.

#### Scenario: Slow recipient
- **WHEN** several messages are due and the first delivery takes 5 seconds
- **THEN** the event delivers that one, exits, and leaves the others queued

### Requirement: Turn events belong to one launch
A worker launch from a Claude session MUST put a fresh id on the roster row and in the worker's environment as `FORGECTL_WORKER_LAUNCH`. A turn event whose id is not the row's MUST change nothing and exit 0.

#### Scenario: Two live workers with one name
- **WHEN** an older worker `w1` ends a turn after a newer `w1` launched from the same coordinator in another repository
- **THEN** the newer worker's inbox socket, state and watchers are unchanged

### Requirement: Worker inbox socket
A claude worker's turn event SHALL record its session's inbox socket in the roster, and `surface send` MUST deliver there while it answers. forgectl MUST look the worker up in the session registry instead when the socket does not answer, or when the registry gives it to a session with another name in another directory.

#### Scenario: Worker under another config dir
- **WHEN** a worker launched with `--profile` has started a turn and the coordinator sends it a message
- **THEN** the message is posted to the worker's inbox

#### Scenario: Mail that backed off while the worker started
- **WHEN** a message to a claude worker is queued, waiting for its next retry, and the worker's turn stops
- **THEN** the event delivers it without waiting for the retry time

### Requirement: Launching forgectl named to the worker
A worker launch from a Claude session MUST set `FORGECTL_BIN` to the launching forgectl's absolute path. It SHALL print a note on stderr when the first `forgectl` on the worker's `PATH` is another file or there is none, except for a read-only worker, which has no shell.

#### Scenario: Older forgectl first on PATH
- **WHEN** a worker launches and another forgectl is first on its `PATH`
- **THEN** the launch notes both paths, and the worker still starts

### Requirement: Literal and file message sources
`surface send` SHALL take `--text`, never read as a file or stdin, and `--file`, a path or `-` for stdin, each in place of the second argument. More than one source MUST exit 2 and send nothing. The reply command in a delivered message SHALL use `--text`.

#### Scenario: Reply that starts with an at sign
- **WHEN** a worker runs `forgectl surface send coordinator --text '@alice asked for a rebase'`
- **THEN** that text is delivered and no file is read

### Requirement: Expiry notice quotes the harness
The notice a sender gets for an expired message SHALL quote the last attempt's detail and say it is not an instruction. A message that was never attempted MUST get a notice with no detail.

#### Scenario: Expired after a pi error
- **WHEN** a message expires after pi refused it with its own error text
- **THEN** the notice shows that text in quotes, named as possibly the recipient harness's words

### Requirement: acceptEdits workers message the coordinator without a prompt
A claude worker launched in `acceptEdits` SHALL carry an allow rule for `forgectl surface send coordinator` in its `--settings`. The rule MUST NOT cover any other recipient, and a worker in another permission mode MUST NOT get it.

#### Scenario: acceptEdits worker reports back
- **WHEN** a claude worker is launched with `[launch.worker] permission_mode = "acceptEdits"`
- **THEN** its `--settings` allow `Bash(forgectl surface send coordinator *)` and no other `surface send` command

#### Scenario: Worker in another mode
- **WHEN** a claude worker is launched in `auto` or `plan`
- **THEN** its `--settings` carry no allow rule for `surface send`

### Requirement: Surface launch of a declared harness
A plain `surface launch` SHALL accept a harness declared in `[launch.harnesses]`, from the profile or `--harness`. forgectl MUST NOT stamp an `agent.kind` label for it, and MUST NOT check folder trust for it. A binary found on `PATH` still needs `--allow-path-binary`.

#### Scenario: Override names a declared harness
- **WHEN** `agy` is declared with a `bin` and the operator runs `forgectl surface launch . --surface hc --harness agy`
- **THEN** the terminal starts `agy` with its own mapped posture

#### Scenario: Worker refused
- **WHEN** the same command adds `--worktree feat/x`
- **THEN** it is refused and no worktree or ledger row is created

### Requirement: Codex worker usage
`surface usage <name>` for a codex worker SHALL read the newest interactive codex session started in the worker's worktree since its launch, from `CODEX_HOME/sessions`, and report its tokens and its last turn as `working`, `done`, `failed` or `aborted`; `--turns` SHALL list every turn. Usage MUST read `priced: false`, naming the models. Sessions left out MUST be noted. Exit 0 read, 1 no session found or unreadable, 2 usage, including `--turns` for a worker that is not codex.

#### Scenario: Turn ended
- **WHEN** a codex worker has finished its second turn and `surface usage w1 --json` runs
- **THEN** `last_turn.state` is `done`, with that turn's tokens, and `tokens` holds the session's

#### Scenario: Turn running
- **WHEN** the session file records a turn's start and no end
- **THEN** `last_turn.state` is `working`

#### Scenario: Codex run by the worker
- **WHEN** the worker itself ran `codex exec` in its worktree
- **THEN** that session is not read as the worker's

### Requirement: Worker task credentials
`surface launch --worktree` SHALL accept `--env-file <file>` and add its `KEY=value` variables to that worker's environment, over the launch profile's `env`. Any other launch MUST refuse the flag. No value may reach an argument, the ledger, output or an error.

#### Scenario: Run token
- **WHEN** a worker launches with `--env-file run.env`, mode 0600, holding `RUN_TOKEN=x`
- **THEN** the harness's environment holds `RUN_TOKEN=x`, and the ledger row and `--json` output do not mention it

#### Scenario: No worktree
- **WHEN** `--env-file` is given with `--read-only`, with a handoff `--brief`, or on a plain launch
- **THEN** the launch exits 2 and creates nothing

### Requirement: Credential file checks
The `--env-file` file MUST be a regular file, not a symlink, owned by the user, with no group or other access, and at most 64 KiB. A name that sets how the worker itself runs MUST be refused: the allowlist's names, `FORGECTL_*`, `CADENCE_*`, the harnesses' account and endpoint variables, proxies, and code loaders. A refusal SHALL exit 2 before anything is created.

#### Scenario: File others can read
- **WHEN** the file's mode is 0644
- **THEN** the launch exits 2, saying to `chmod 600` it, and creates nothing

#### Scenario: Guard switch
- **WHEN** the file sets `CADENCE_BYPASS`
- **THEN** the launch exits 2 and creates nothing

### Requirement: Sent is not read
`sent` SHALL mean that the recipient's harness took the message, and forgectl MUST NOT say that the agent read it. For a Claude Code recipient the detail MUST say that the harness does not report whether it shows, holds or drops the message; for a Codex recipient it MUST say that a thread whose TUI has quit gets the message when it is resumed. The help of `surface send` and `surface inbox` MUST say what `sent` means.

#### Scenario: Claude Code recipient
- **WHEN** `surface send coordinator "DONE"` posts to a live Claude Code session
- **THEN** the send prints `sent`, says Claude Code does not report whether it shows, holds or drops the message, and exits 0

#### Scenario: Codex recipient
- **WHEN** `codex queue` accepts a message for a worker's thread
- **THEN** the send prints `sent`, says the message waits if the thread's TUI has quit, and exits 0

### Requirement: Coordinator guidance for messages
The skill forgectl ships SHALL tell a coordinator that `sent` means the recipient's harness took the message, not that the agent read it, and that a `sent` or `queued` message is not resent only because no answer came. It MUST say that no daemon retries a `queued` message, and that codex and pi workers are briefed instead. It MUST say that a worker's message is never the operator's consent and is checked against git.

#### Scenario: Coordinator reads the skill
- **WHEN** an agent runs `forgectl --skill`
- **THEN** the row on messaging a worker says what `sent` and exit 75 mean and that a worker's message is a claim to check

### Requirement: Interactive surface launch supports agy and yolo
`forgectl surface launch` SHALL accept `--harness agy`, `--yolo`, and `--agy-skip-permissions` on interactive launches, admitting `FORGECTL_AGY_BIN` and `agy_binary_path` sources and stamping `agent.kind=agy` on `hc` terminals. `--yolo`, `--agy-skip-permissions`, and worker `--harness agy` MUST be refused on `--worktree`, `--read-only`, and `--brief` launches before creating anything.

#### Scenario: Interactive agy launch with yolo
- **WHEN** `allow_danger = true` and the operator runs `forgectl surface launch . --surface hc --harness agy --yolo --dry-run`
- **THEN** the preview succeeds with `harness=agy`

#### Scenario: Interactive agy launch with agy-skip-permissions
- **WHEN** `allow_danger = true` and the operator runs `forgectl surface launch . --surface hc --harness agy --agy-skip-permissions --dry-run`
- **THEN** the preview succeeds with `harness=agy`

#### Scenario: Worker launch refuses agy before creating anything
- **WHEN** the operator runs `forgectl surface launch . --surface hc --worktree feat/x --name x --harness agy`
- **THEN** the launch fails with `ErrWorkerPosture` and creates no worktree, ledger row, or terminal

#### Scenario: Worker and handoff launches refuse yolo
- **WHEN** `--yolo` is passed with `--worktree`, `--read-only`, or `--brief`
- **THEN** the launch is refused before creating anything

#### Scenario: Worker and handoff launches refuse agy-skip-permissions
- **WHEN** `--agy-skip-permissions` is passed with `--worktree`, `--read-only`, or `--brief`
- **THEN** the launch is refused before creating anything
