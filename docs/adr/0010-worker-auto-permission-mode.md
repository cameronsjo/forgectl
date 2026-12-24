# 0010. Worker `auto` permission mode: per-machine opt-in behind a hardening floor

**Superseded in part** (2026-12-22): the background work queue and `surface intake gh` are removed, so what this ADR says about the drain, intake and `queue.json` is history. The worker posture stands, and so does `FORGECTL_DRAIN_WORKER`: every worker launch still sets it, and `surface launch`, `brief`, `close` and `forget` refuse when it is set.

**Status: Accepted** (Decisions 1 to 3 superseded by the second 2026-10-07 amendment: `auto` is allowed for workers without the floor. The 2026-10-08 amendment makes workers full harnesses: it supersedes the settings isolation, `--safe-mode`, the `SendMessage`/`RemoteTrigger` deny rules, and every earlier claim here that a merge, `gh api` or another outward command still prompts. The operator's own allow rules now decide that. The first 2026-10-20 amendment adds an optional operator file and tool list that can only trim a worker. The second denied `forgectl tasks done` to every claude worker; it was withdrawn on 2026-11-25 when that command was removed. The 2026-12-18 amendment makes `auto` the built-in worker mode and sends every worker shell command to the classifier.)

Date: 2026-10-05

## Context

The herdr coordinator plan (`docs/plans/2026-09-28-forgectl-herdr-coordinator.md`) starts claude workers at `acceptEdits`. The interim worker floor in `applyWorkerFloor` (`internal/launch/invocation.go:136-178`) allows only `plan`, `default`, and `acceptEdits` for claude, and `read-only` or `workspace-write` with `untrusted` or `on-request` approvals for codex. Anything else is refused.

An `acceptEdits` worker edits files without asking but stops at every shell command. A queue that dispatches workers unattended (the atelier drain) then spends most of its time in `needs-you`: every `go test`, `git commit`, and `gh pr create` waits for the operator. Claude Code's `auto` mode sends each tool call to a classifier instead of the operator. That removes the stall, and it replaces the operator's judgment on every shell command with the classifier's.

Today an unattended worker can reach far more than its worktree:

- It loads its branch's `.claude/settings.json` hooks, `.mcp.json` servers, and `CLAUDE.md` with no review (forgectl#1050).
- It loads the operator's user settings: every enabled plugin, every user hook (which runs outside any sandbox), and plugin MCP servers that can drive herdr panes without the herdr socket.
- It inherits the operator's keychain `gh` login, which can merge, push to any branch, and write to any repo the operator can.
- It can rewrite the shared `.git` refs of the repo it was branched from, so the next worker's "base" can be a commit it chose (not closed: workers in one repository are mutually trusting; see the 2026-10-06 amendment).
- Its tools run as the operator's macOS user. Claude Code's sandbox covers Bash and its child processes only; Read, Edit, Write, and WebFetch are decided by the permission layer.

`auto` turns each of these from "the operator approves each command" into "the classifier approves it". This ADR decides when a worker may run in `auto`, and what must be true first.

## Decision

1. **`auto` is a per-machine opt-in, off by default.** A worker may start in `auto` only when the machine's forgectl config sets `[surface.worker] allow_auto = true`. A missing file or key means `false`. The value is read at each launch, never cached by a running drain. Work machines keep it `false`.
2. **The opt-in is refused on an unsafe machine.** `allow_auto = true` is refused (the launch fails and `doctor` reports why) when the config file is a symlink or chezmoi-managed, or when a TCC probe shows the launch context holds Full Disk Access (a Claude session started under cmux does).
3. **`auto` is allowed only when the whole floor below holds at launch.** The launch checks each item and refuses naming the first one missing. It never falls back to `acceptEdits` silently: a refused launch is a `failed` row the operator sees.
4. **`dontAsk` and `bypassPermissions` stay refused for workers**, whatever the config says. The worker allowlist becomes `plan`, `default`, `acceptEdits`, `auto`, with `auto` gated by items 1 to 3. A mode Claude Code adds later stays refused until an amendment to this ADR names it. The mode ranking the stricter-of merge needs is forgectl#1043; its test includes the mutation "add `dontAsk` to the allowlist goes red".
5. **The hardening floor:**
   - **Only forgectl's settings load.** The worker starts with `--setting-sources` limited so user and project settings do not apply, a forgectl-supplied `--settings` file with plugins disabled, and `--strict-mcp-config` with a forgectl-supplied MCP config. A test proves a herdr-driving plugin tool is unreachable from a worker.
   - **Branch config is not loaded unreviewed** (forgectl#1050 fixed first). Project settings and hooks from the worktree are ignored, or checked byte-for-byte against the base commit.
   - **A new branch starts at GitHub's default head (forgectl#1061).** A correctness fix, not a control: it stops a stale local `HEAD` being the base, and does not stop an earlier worker choosing the next one's base (see the 2026-10-06 amendment).
   - **Bash sandbox, deny by default.** Reads under the home directory are denied except the worktree and named toolchain caches. Writes are limited to the worktree and the temp dir. Network goes through an allowlist (GitHub, the package registries the repo profile names). `allowUnsandboxedCommands = false` with no `excludedCommands`, so a failed command cannot retry outside the sandbox.
   - **Non-Bash tools denied the same paths.** `permissions.deny` rules cover Read, Edit, and Write on forgectl's config and state dirs (including the legacy `claunch` path and any `XDG_*` override), `~/.claude`, `~/.dotfiles`, `~/Library/LaunchAgents`, shell startup files, and `~/.local/bin`. WebFetch and WebSearch are denied.
   - **`useAutoModeDuringPlan = false`** (forgectl#1060) in the worker settings file for every worker mode, so a `plan` worker's shell commands do not go to the classifier.
   - **Worker GitHub identity.** Workers do not use the operator's GitHub identity. Each worker gets a short-lived installation token from a forgectl "worker" GitHub App, minted by the drain at launch, scoped to the one repo, with contents write (push branches) and pull-requests write (open PRs). The token is masked from the sandbox's environment and substituted only on requests to `api.github.com`. The keychain `gh` login is unreachable. `drain stop` and `surface close` revoke the token. Merging is closed to this identity by the ruleset (ADR-0011), not by deny rules.
   - **Deny rules as a second layer** for `gh pr merge`, `gh api` with a write method, and `git push` to the default branch. They catch mistakes; the ruleset is the control.
6. **A security review gates the switch.** A security review on an Opus-class model reads the file set below before `allow_auto` is set to `true` on any machine: `internal/launch/{invocation,profile,launch}.go` (`applyWorkerFloor`, `ResolveBinary`), `internal/surface/worker/{worktree,ledger}.go`, `internal/surface/herdradapter/`, `internal/exec/sensitive.go`, `internal/gitenv/gitenv.go`, `internal/config/{config,usage_base}.go`, the worker settings file, the sandbox profile, and the token-minting path.

## Consequences

- The remaining risk is stated plainly: **an `auto` worker runs as the operator's macOS user, minus what the sandbox and deny rules remove, with the classifier as its only per-call check.** Anything the deny-by-default read rule allows and anything the classifier approves is reachable by a worker following instructions planted in an issue body, a fetched branch, a dependency, or a review comment. Running workers as a separate macOS user would remove most of this; it is the next step if the floor proves leaky.
- A worker cannot merge anything, because its GitHub identity holds no merge path the ruleset accepts. (Deferred: see the second 2026-10-06 amendment; workers use the operator's identity, which can merge.)
- The drain's `needs-you` rate falls on machines that opt in and stays as it is elsewhere. The pane shows each worker's mode.
- T5 (worker profile) grows to carry the floor, and moves ahead of the queue and drain so no unattended `auto` run happens first.
- Turning `auto` off is one config edit (`allow_auto = false`), effective at the next launch. `drain stop` also revokes every live worker token. Running workers keep their permission mode until closed.
- `forgectl doctor` prints the effective `allow_auto` value and each floor item's status (ADR-0008 rule 4).

## Alternatives considered

- **Keep workers at `acceptEdits` permanently.** Safe, and the drain stalls at every shell command. Declined by Cameron in the atelier plan.
- **`dontAsk` or `bypassPermissions`.** No permission layer at all; the sandbox would be the only control. Declined.
- **A long-lived fine-grained PAT per repo.** Pull-requests write can merge through the API whatever the deny rules say, and stopping the drain leaves it live. Replaced by the worker App's short-lived tokens.
- **A machine-user account pushing to a fork.** Cannot merge, but is a long-lived credential and does not make GitHub enforce the merge policy. Declined in favor of the App pair.
- **Turn `auto` on everywhere once the floor ships.** Makes the work machine's posture depend on a home-machine decision. Declined: per-machine opt-in.

## Amendment 2026-10-06: workers in one repository are mutually trusting

Workers run in linked worktrees under `<repo>/.claude/worktrees/`, so they share the main checkout's `.git`. A worker has to write that `.git` to commit: its objects, its refs, and its worktree's admin directory. A worker that is sloppy or compromised can therefore change what the next worker in the same repository sees, and no check that reads the shared `.git` can detect it. The security review of forgectl#1126 named four such paths:

- **C1:** rewrite `remote.origin.url`, an `insteadOf` rule, or an `include.path`, so forgectl reads a different repository's default branch.
- **C2:** plant a forged object under the real head's hash. Git does not re-hash an object on a local read.
- **I1:** add config or hooks that a later git call in the main checkout runs.
- **I2:** plant `refs/heads/<branch>` or `refs/remotes/origin/<branch>`, so the next worker's branch "exists" at a chosen commit.

Cameron's decision: keep shared worktrees and accept this boundary. The threat this floor addresses is accidents and a sloppy worker, not an adversarial one. Per-worker clones were declined: a separate `.git` per worker would remove these paths, at a cost of disk space, clone time, and branches that reach the operator's checkout only through GitHub. forgectl#1061's base from GitHub stays as a correctness fix, because a checkout's `HEAD` is often stale. It is not a control against these paths.

Known-boundary rule: a review finding that needs a hostile earlier worker, or another attacker chain past this boundary, is recorded here, not designed against.

## Amendment 2026-10-06: workers run as the operator, unsandboxed

Cameron's decision: skip the worker GitHub App, the Bash sandbox, and the ruleset change. Workers keep running as the operator.

- **Identity.** A worker uses the operator's keychain `gh` login and SSH keys (`SSH_AUTH_SOCK` stays in the environment allowlist). It can push to any branch, merge, and write to any repository the operator can, and the SSH agent signs for every host the operator's keys reach, not only GitHub.
- **No OS sandbox.** A claude worker's tools run as the operator's macOS user with no Claude Code sandbox. A codex worker runs in Codex's own sandbox at its configured `--sandbox` level.
- **What bounds a worker.** Its brief, which forbids merging its own PR and touching the default branch, plus what forgectl already enforces: the settings and MCP isolation, `--safe-mode`, the environment allowlist, and the `SendMessage` and `RemoteTrigger` deny rules (`docs/herdr.md`, "What a claude worker loads"). The isolation applies to claude workers only; a codex worker gets just the environment allowlist (forgectl#1092). Nothing enforces "a worker cannot merge or push to `main`". The brief asks for it; the operator's identity allows it.
- **`auto` stays refused.** (Superseded by the second 2026-10-07 amendment: `auto` is allowed.) Decision 3 still holds: `auto` needs the whole floor, and the floor's sandbox and worker-identity items are not built. Workers stay capped at `acceptEdits` (`workerMaxPermissionMode`). Claude Code's built-in read-only commands and, under `acceptEdits`, file commands inside the worktree run without a prompt; commands that act outward, such as `gh pr merge` and `ssh`, prompt the operator (`git push` is pre-approved for `acceptEdits` workers since the 2026-10-07 amendment).

The floor items "Bash sandbox", "Non-Bash tools denied the same paths", "Worker GitHub identity", and "Deny rules as a second layer", and ADR-0011's restrict-updates ruleset, are deferred, not rejected. forgectl#1134 lists where each would change if workers need a sandbox later.

## Amendment 2026-10-07: a fixed allow list for `acceptEdits` workers

Approved with the atelier P2 plan (forgectl#1137): more autonomy by an allow list, not a broader mode. An `acceptEdits` worker's `--settings` pre-approves `go test`, `go build`, `make`, `git add`, `git commit`, `git push`, `gh pr create`, and `gh pr view`. A merge, `gh api`, or any other command typed on its own still prompts. Workers in other modes get no list. This loosens the default above ("every outward command prompts") on purpose, within the "accidents, not adversaries" boundary:

- `git push *` cannot be limited to the worker's branch; only a repository ruleset refuses a push to `main`. forgectl's and cadence's `estate-main` rulesets do. A repository without one does not.
- Four listed commands can run any other command with no prompt, so the list does not bound what a worker can do: `go test` and `make` run repository code the worker can write itself, `go test -exec` and `go build -toolexec` run a named program, and `git push --receive-pack` (or `--exec`) runs a command through `sh -c`. A worker can therefore merge or push with the operator's identity without a prompt; the prompts catch an accident, not a determined worker.

Widening the list needs its own security review. `auto` stays refused (superseded by the next amendment).

## Amendment 2026-10-07: `auto` is allowed for workers

Decision (chief-of-staff, 2026-10-07, after Cameron's work machine reported forgectl refusing `auto`): a worker may run in `auto`. The worker cap rises from `acceptEdits` to `auto`; `dontAsk` and `bypassPermissions` rank above it and stay refused. This supersedes Decisions 1 to 3 and the 2026-10-06 line "`auto` stays refused":

- **Opt-in per machine.** `[launch.worker]` defaults to `acceptEdits`. A machine opts in with `[launch.worker] permission_mode = "auto"`. There is no separate `allow_auto` key and no refusal for chezmoi-managed config or Full Disk Access (Decisions 1 and 2 are not built).
- **No floor first.** The sandbox, the worker App, and the deny-rule second layer stay deferred (forgectl#1134). An `auto` worker runs as the operator, unsandboxed, with Claude Code's classifier as the only per-call check on what the mode does not approve on its own (reads and in-worktree edits are approved without it). The Context section's list of what a worker can reach applies in full; the classifier, not the operator, now approves each item.
- **What still applies:** the settings and MCP isolation, `--safe-mode`, the environment allowlist, the `SendMessage` and `RemoteTrigger` deny rules, and `useAutoModeDuringPlan = false`. An `auto` worker gets no allow list: allow rules would skip the classifier.
- **Measured** with `claude -p` on Claude Code 2.1.289 and the exact worker argv: the session started in `auto` (`permissionMode=auto` in its init event), and a Bash command ran through the classifier. So the isolation flags do not hide `auto`. The availability of `auto` itself depends on the account and model.
- **Why not `acceptEdits` plus the allow list only:** under `acceptEdits` every command off the list waits for the operator, and the list does not bound a worker anyway. The classifier checks the calls the list would wave through. It can allow `ssh` and `git push` to the default branch; by default it blocks merging a PR no human approved.

## Amendment 2026-10-08: workers are full harnesses

Cameron's decision: a claude worker loads what an ordinary session he starts loads. forgectl drops the isolation flags (`--setting-sources ""`, `--strict-mcp-config` with an empty config, `--no-chrome`, `--safe-mode`) and the `SendMessage` and `RemoteTrigger` deny rules. This supersedes the floor items "Only forgectl's settings load" and "Branch config is not loaded unreviewed", the slice-1 deny rules, and the plan to scope `SendMessage` to the launching session (no longer needed: nothing is denied).

What a worker now has, stated plainly:

- The operator's user settings, including allow rules such as `Bash(gh:*)`, `Bash(git:*)` and `Bash(curl:*)`. A worker can run `gh pr merge` or `gh api` writes without a prompt; only repository rulesets and its brief stand in the way of a merge.
- Every MCP server the operator has, plugin-provided ones included. herdr-bridge can type into any herdr pane, the coordinator's included; board can post.
- `SendMessage` to any session on the machine, and `RemoteTrigger`.
- The operator's `CLAUDE.md`, rules, skills, plugins and hooks, and project auto-memory, which the worker can also write.
- The branch's own `.claude/settings.json` hooks and `.mcp.json`. Workers in one repository are already mutually trusting (2026-10-06 amendment).

What forgectl still sets: the permission-mode ceiling (`auto`; `dontAsk` and `bypassPermissions` refused), the environment allowlist (so a worker started from a Claude session does not inherit that session's own variables), `useAutoModeDuringPlan = false`, and the `acceptEdits` allow list.

The boundary is the one this ADR already records: accidents, not adversaries. The worker runs as the operator, and its instructions are the only thing asking it not to merge or reach other sessions.

## Amendment 2026-10-09: intake needs a person at a terminal

**Superseded** (2026-12-22): `surface intake gh` is removed. The worker marker below stays, on the commands that remain.

`forgectl surface intake gh` turns labeled GitHub issues into queue rows, and its author, labeler and edit checks prove only that something holding the operator's `gh` login acted. A worker holds that same login, so a prompt-injected worker could file an issue, apply `queue:drain`, and have the next intake run launch another unattended worker from it. An independent security review raised this, and Cameron ruled that a person confirms at a terminal.

- **Terminal confirmation.** A real intake run shows each candidate and queues them only when `yes` is typed at the controlling terminal. stdin must be a terminal and the answer is read from `/dev/tty`, so piped input never counts. There is no flag that skips it; tests inject the confirmer in code.
- **Worker marker.** Every worker launch sets `FORGECTL_DRAIN_WORKER=1`, and these commands refuse to run when it is set: intake, `surface enqueue`, `surface launch`, `surface brief`, `surface close`, `surface dequeue`, `surface merge` and the drain's `start`, `stop` and `_drain` with exit 2, and `tasks done` and `tasks mcp` with exit 4 (refused, ADR-0015). A worker can unset it, so it is a courtesy refusal, not a boundary.
- **Admitting event on the row.** Each intake row records `labeler` and `labeled_at` beside `source` and `author`.

This is a stopgap. A worker can give itself a terminal (`script`, `expect`, a pty library, `tmux send-keys`) or type into any herdr pane through herdr-bridge (2026-10-08 amendment). Cheaper still, it can skip intake entirely and write a row straight into the drain's `queue.json`: the file is mode 0600 and owned by the operator, which the worker is, and rows carry no signature, so the drain launches that row with no terminal and no marker check. So the confirmation makes a person the expected reader of the candidate list; it does not prove a person typed the answer. It stops accidents, not adversaries, and it puts a person back in a loop the plan meant to run unattended. The real fix is the one this ADR already names: a separate agent identity for workers (the per-worker GitHub App token, forgectl#1134), so the labeler check can tell the operator from a worker.

## Amendment 2026-10-20: an operator file can trim a worker

The full-harness decision (2026-10-08) stands as the default. `[launch.worker] settings` lets the operator hand claude workers a JSON file that forgectl merges into their `--settings` (forgectl#1323). Its purpose is context, not containment: a worker with one bounded task does not need every plugin's skills and agents, the operator's output style, or every mod.

The file can only remove things. forgectl accepts `enabledPlugins` (false only), `skillOverrides` (`off` only), `outputStyle`, and `permissions.deny`, and refuses everything else, so no file can raise a worker past the floor, add an allow rule, or add a hook. Removing is not the same as safe: turning off a guard plugin removes its protections. A key forgectl sets keeps forgectl's value. Deny rules are held to the shape the Claude Code settings schema accepts, because one rule Claude Code rejects voids the whole document, forgectl's `useAutoModeDuringPlan = false` included (forgectl#694).

This does not restore the 2026-10-05 isolation. A worker still loads the operator's user settings, allow rules, hooks and MCP servers unless the file turns a plugin off. Turning off a guard plugin (`cadence-guardrails`) is possible and is the operator's call.

`[launch.worker] tools` is the same kind of trim: a built-in tool allowlist passed as `--tools`. It only removes tools, and forgectl checks only that each entry is shaped like a tool name, since Claude Code drops unknown names without an error.

## Amendment 2026-10-20: one deny rule for board closes

*2026-11-25: withdrawn. The `forgectl tasks` command was removed (#1511), so the deny rule went with it; workers carry no built-in deny rule again, and `[launch.worker]` can still add one.*

Every claude worker's `--settings` now carries one deny rule, `Bash(forgectl tasks done:*)`, in every permission mode. A board close cannot be undone, and the operator or the coordinator closes a task once its work lands. The `FORGECTL_DRAIN_WORKER` refusal (2026-10-09 amendment) already stops `tasks done` in a worker, but a worker can unset the variable. A deny rule holds over the operator's own allow rules, so it backs that refusal up. Before this, chief-of-staff's own `launch-workers.sh` added the rule, and drain workers went without it.

This narrows the 2026-10-08 amendment's "nothing is denied" by one rule. A worker is otherwise still a full harness. The rule covers the shell command only: a board MCP tool (`complete_task` and the like) is still asked against in words, in the worker rule.

## Amendment 2026-10-20: workers get a GitHub App identity

Cameron's decision (cameronsjo/forgectl#1309): workers stop acting on GitHub as the operator and use a GitHub App, `forgectl-worker`, not a machine user. A machine user's fine-grained token cannot reach repositories another personal account owns, so it would need a classic `repo` token, broad and valid for up to a year. An App token is scoped to one repository and a fixed permission set, and expires in an hour.

- With `[surface.identity]` configured, each launch mints a token for the worker's one repository (Contents and Pull requests write, Issues and Metadata read) and hands it over through a private `gh` config directory. `git` pushes over HTTPS with it and commits as the bot; `SSH_AUTH_SOCK` leaves the allowlist. The drain refreshes the token; close and reap revoke it.
- Intake refuses a candidate the bot authored or labeled. Terminal confirmation stays, because a worker can still write `queue.json` directly.
- A mint failure refuses the launch rather than falling back to the operator.

What it does not change: a worker still runs as the operator's uid, so it can read the operator's keychain `gh` login and the App key on purpose. This fixes attribution and accidents, not adversaries (cameronsjo/cadence-ecosystem ADR-0046). The sandbox in forgectl#1134 §4 remains the path to containment. Behavior: `openspec/changes/worker-github-app/`.

## Amendment 2026-11-18: unapproved project MCP servers start off

Cameron's report (cameronsjo/forgectl#1456): a worker waited about five hours on Claude Code's "new MCP servers found in this project" dialog. Claude Code reads `.mcp.json` in the directory it starts in and every directory above it, and keeps approvals per project directory, so each new worktree asks again with nobody there to answer.

This narrows the 2026-10-08 amendment's "the branch's own `.mcp.json`": a claude worker's `--settings` sets `disabledMcpjsonServers` to every project `.mcp.json` server not approved in the worker's user settings or the worktree's own project or local settings, and the launch names them in a note. A server the operator approved, and every user-scope and plugin MCP server, still loads. `--strict-mcp-config` was not used, because it drops those too. To give workers a project server, approve it in user settings.

## Amendment 2026-12-18: workers default to `auto`, and every shell command goes to the classifier

Cameron's decision (best-practices setup series, cameronsjo/cadence-ecosystem `docs/plans/2026-12-18-best-practices-setup-series.md`, Task 1b): a claude worker with no `[launch.worker] permission_mode` starts in `auto`, not `acceptEdits`. The cap stays `auto`. This supersedes the 2026-10-07 line "`[launch.worker]` defaults to `acceptEdits`".

- **Every shell command reaches the classifier.** In `auto`, a Bash allow rule skips the classifier, and a worker loads the operator's allow rules (2026-10-08 amendment), such as `Bash(git:*)`, `Bash(bash:*)` and `Bash(curl:*)`. Without a change, flipping the default would leave those commands unchecked and send only the rest, which used to wait at a prompt, to the classifier. So every claude worker's `--settings` now carries `autoMode.classifyAllShell: true`. In `auto`, Claude Code then drops every Bash allow rule and sends each shell command to the classifier. The worker carries the key itself, so the guarantee does not depend on a machine's user settings being current.
- **Measured** on Claude Code 2.1.352, with an empty `CLAUDE_CONFIG_DIR` so no user settings load, `claude -p --permission-mode auto --settings <json>` with `Bash(ls:*)` allowed: the debug log reads `Ignoring dangerous permission Bash(ls:*) ... (bypasses classifier)` only when `--settings` sets the key to true. With the key absent, or set to false, the rule stays. A user-level `true` is not undone by a `false` in `--settings`.
- **What the coordinator sees changes.** Under `acceptEdits`, any command off the allow lists stopped at a prompt, a blocking screen the coordinator reports, so a person saw it. Under `auto`, the classifier approves or refuses it, and the coordinator does not see an approved command. A refusal is returned to the worker, which tries another way. After 3 refusals in a row or 20 in a session, Claude Code shows a prompt, and the worker waits there as `needs-you`.
- **Unchanged:** `useAutoModeDuringPlan = false` for a worker set to `plan`; the `acceptEdits` allow list, which an `acceptEdits` worker still gets; `dontAsk` and `bypassPermissions` stay refused. An operator who wants the old behavior sets `[launch.worker] permission_mode = "acceptEdits"`.

The boundary is still accidents, not adversaries (cameronsjo/cadence-ecosystem ADR-0046). The classifier is the only per-call check on an `auto` worker's shell, as the 2026-10-07 amendment says; this amendment makes that check cover every shell command.

## Amendment 2026-12-24: `acceptEdits` workers message their coordinator without a prompt

An `acceptEdits` worker stopped at a permission prompt each time it reported back, because `forgectl surface send` was not on its allow list (cameronsjo/forgectl#1193). The list now also has `Bash(forgectl surface send coordinator *)`. Workers in other modes are unchanged: `auto` sends the command to the classifier, and `plan` asks.

- **One recipient.** The rule names `coordinator`, the session that launched the worker. A send to any other name still prompts, and worker-to-worker messages stay off.
- **Files.** `--file` and `@path` let the worker send a file it names to the coordinator, on the same machine. That adds no reach: the worker can already read the file, and the 2026-10-07 list already lets it run any command and push.
- **What the coordinator receives** is marked as another agent's text, so it cannot approve anything.

## Amendment 2026-12-24: a launch can give a worker task credentials

The owner's decision (cameronsjo/forgectl#1239, 2026-10-14): loosen the worker environment for env-file credentials only. A settings overlay and a per-worker plugin set stay closed until a real task needs them.

`surface launch --worktree` takes `--env-file <file>`: a private file whose variables are added to that one worker's environment, after the allowlist. An external scheduler uses it to give a worker a run id and a short-lived token to report back with.

- **Credentials, not configuration.** Names that set how the harness, its hooks, its shell or its loader runs are refused, so a wrong file does not turn a guard off, switch the account or change the posture. The list covers known cases and stops no adversary. A cloud provider key is allowed as a task credential, although a harness that bills through that provider would use it.
- **The file must be private** (regular, owned by the operator, no group or other access), and values never reach an argument, the ledger, output or an error.
- **No containment is claimed.** A worker runs as the operator and can read and print what it is given. The boundary is the token's own scope and expiry.
