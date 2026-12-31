# Threat model

Threat model: cooperative, with adversarial edges at PR and issue content, cloned
repositories, and anything that connects to `docs serve` or `desk serve`.

This file says what forgectl defends against and what it does not, so a
reviewer does not have to guess. Every statement here comes from reading the
code at the time of writing (2026-12-31). Claims we could not confirm in code
are marked **unverified**. File references are `path:function`. The ADRs in
`docs/adr/` give the reasons behind several of these decisions; this file only
states the result.

## What forgectl is and who runs it

forgectl is a Go binary (`main.go`, commands under `internal/cli/`) with three
companion binaries under `cmd/` (`forgectl-docs`, `forgectl-desk-serve`,
`forgectl-sessions`). One developer runs it on their own workbench, usually a
macOS machine reached over SSH. It starts Claude Code, Codex, Pi and
Antigravity sessions with a project's settings, opens workers and reviews in
herdr-core (`hc`) terminals, runs signed workflows, reviews pull requests in a
locked-down agent, queues scripts for a person to approve (`desk`), edits
`.env` and sops files, replaces credentials (`creds`), runs recurring jobs
(`schedule`), and cleans up disk.

It is run by the operator and, very often, by AI agents acting for the
operator in the same user account. There is no shared server and no
multi-tenant mode, and everything runs as the operator's uid. Other local
accounts on the same machine are in scope at the surface launch socket
(trust boundary 11), which refuses another uid, and at `desk serve`, whose key
sits in an owner-only file (boundary 8). `docs serve` on its default loopback
bind has no authentication, so another local account can read it (see Known
gaps).

## Overall posture

- **Cooperative by default.** Most guards exist to stop an honest agent or a
  tired operator from making a costly mistake: writing a secret into argv,
  deleting the wrong directory, running a changed script. They are not built
  to stop a determined process running as the same user. ADR-0010 and ADR-0012
  say this in so many words.
- **Adversarial at the edges.** Text from pull requests, issues, cloned
  repositories and network peers is treated as hostile. Those edges have real
  controls, listed under trust boundaries below.

## Assets

1. **Secrets in env files.** Values in `.env`-shaped and sops-encrypted files
   (`internal/env`, `internal/sops`).
2. **The operator's identities.** The `gh` login, `SSH_AUTH_SOCK`, the age key
   sops uses, and the GitHub App private key in the macOS keychain
   (`internal/githubapp:ReadKey`). Only `doctor` reads the App key today; no
   command mints a token from it, and workers act as the operator.
3. **Repository integrity.** The default branch of the operator's repos.
   forgectl itself merges only the pull requests `creds replace` opens
   (`internal/creds/replace.go:merge`).
4. **The workflow signing key and trust chain.** A Secure Enclave key
   (`helper/forgectl-bless-helper`), the root-owned anchor
   `/etc/forgectl/trust-anchor.pub` and the signed trust store
   (`internal/bless/verify.go:TrustedStore`).
5. **Code that runs on the operator's behalf.** Blessed workflows, desk items,
   scheduled jobs, resume hooks, a repository's credential scripts, worker
   sessions.
6. **The operator's files and data.** Project trees, caches and docker volumes
   that `clean` can delete.
7. **The operator's attention.** The terminal, which hostile text could spoof,
   and approval prompts, which hostile text could steer.

## Actors

| Actor | Kind | What it can do |
| --- | --- | --- |
| Operator at a terminal | Cooperative | Everything. Approves desk items and credential replacements. Merges worker PRs and posts reviews outside forgectl, which does neither. |
| Agent session (Claude Code, Codex, Pi, Antigravity) driven by the operator | Cooperative, error-prone | Runs forgectl with the operator's uid and environment. Expected to make honest mistakes, not to attack. |
| Worker session started by `surface launch --worktree` | Cooperative, error-prone | Runs unattended as a full harness: the operator's settings, allow rules, hooks, MCP servers and plugins, plus the branch's own `.claude/` and `.mcp.json`, with the operator's `gh` login and SSH agent (ADR-0010). A Claude worker's permission mode is capped at `auto`; a Pi worker has no mode cap. Reads hostile repo and issue text. |
| PR author or reviewer comment author on GitHub | Adversarial | Controls the diff, PR body and comments that the reviewer agent reads. |
| Issue author | Adversarial | Controls issue titles that `review` lists and a checklist that `desk import-linear` turns into asks. No command turns an issue into a worker brief, but a worker or coordinator can read one with its own tools. |
| A cloned or reviewed repository | Adversarial | Controls `CLAUDE.md`, `AGENTS.md`, `.claude/`, `.mcp.json`, git config inside the tree, and file contents. |
| Network peer of `docs serve` or `desk serve` | Adversarial | Sends HTTP requests, including from a browser page on another origin. |
| Another local account (different uid) | Adversarial | May reach sockets and files in shared or temp directories, and replace a program in a directory it can write. Refused at the surface launch socket (peer-uid check) and at `desk serve` (owner-only key file); not refused by `docs serve` on loopback. See Known gaps for what remains. |
| GitHub API and Homebrew | Trusted third parties | Answers forgectl's reads; supplies forgectl's own updates. |
| Another process as the same uid | Out of scope | Can already read and write anything forgectl can. See below. |

## Trust boundaries

### 1. Secrets stay out of argv, logs and stdout

- `env set KEY` reads the value from piped stdin, a no-echo prompt, or the
  clipboard, never argv (`internal/cli/env.go:resolveSetValue`,
  `internal/clip`). Success output names only the key and path.
- The target must resolve inside the current git repo and be an env-shaped
  name (`internal/env/locate.go:resolveTarget`). `env keys` and `env check`,
  which print names only, may also read a file outside a repo
  (`ResolveReadTarget`). `--any-file` needs a terminal and a confirmation
  showing the resolved path (`internal/cli/env.go:clearEnvTarget`).
- Writes are atomic and fd-relative: the parent directory is pinned with
  `O_NOFOLLOW|O_DIRECTORY`, the temp file is `0600`, `O_EXCL|O_NOFOLLOW`, in a
  scratch directory whose `.gitignore` is written first
  (`internal/env/write.go:writeAtomicTracked`, `internal/env/dir_unix.go`).
- `env set --sops` runs sops with only key paths and file paths in argv; the
  value reaches sops through a nonce-guarded re-invocation of forgectl as the
  editor (`internal/sops/driver.go:setLocked`,
  `internal/cli/sops_edit.go:runSopsEdit`). The landed value is decrypted back
  and compared, and the file is restored on any failure.
- `env get --clipboard` passes the value to `pbcopy` on stdin and has no print
  path.
- `creds` lists names only. `creds replace` takes a value from the same three
  sources and writes it the same sops way (`internal/cli/creds.go:sopsSlotWriter`).
- `surface launch --env-file` gives one worker extra variables from an
  owner-only file (`internal/cli/surface_envfile.go:readCredentialEnv`). The
  worker can read and print them.
- `audit secrets` runs gitleaks with `--redact` and keeps no match text
  (`internal/audit/gitleaks/scan.go`).

### 2. Hostile repository content: what is filtered, and where

Only PR-review checkouts are quarantined. Workers load their branch's
`.claude/` and approved `.mcp.json` servers (ADR-0010).

- Workflows load only from the operator's config directory or the embedded
  builtins, never from the current directory or a cloned repo
  (`internal/workflow/builtins.go:Load`).
- Before the reviewer agent works in a PR checkout, instruction carriers (`CLAUDE.md`,
  `AGENTS.md`, `.claude/`, `.mcp.json`, `.cursor/` and others, nested copies
  included) are renamed out of the way (`internal/quarantine/quarantine.go:Hide`).
- Gitea clones, and the clones and worktrees `pr` and workflows make, refuse
  the `ext` and `fd` git transports and put `--` before the URL
  (`internal/gitenv:RunRefusing`, `internal/projects/gitea.go:cloneFromGitea`,
  `internal/sandbox/sandbox.go:SandboxIn`). GitHub clones run
  `gh repo clone`, which resolves the URL itself, with git's transport
  variables removed from the environment and no protocol refusal of forgectl's
  own (`internal/projects/github.go:cloneRepo`). The worktree adds of
  `projects` and `surface` run with hooks off (`internal/gitenv:RunNoHooks`);
  the status reads of `projects` and `clean` run with filters off too
  (`RunUnfiltered`).
- Claude workers get project `.mcp.json` servers the operator has not
  approved turned off (`internal/launch/workermcp.go:pendingProjectMCPServers`).
- `surface launch` refuses a folder the harness has not trusted
  (`internal/cli/surface_trust.go`).

### 3. The PR reviewer is read-only

This describes the Claude reviewer, the only one allowed on a PR. Codex can run
any command, so it is refused for PR code and needs `--operator-authored` for
local code (`internal/pr/provenance.go:CheckAgentForReview`).

- The reviewer starts with `--setting-sources ""`, strict MCP config and a
  `0400` settings file forgectl writes outside every writable root
  (`internal/pr/launch.go`, `internal/pr/reviewtmp.go:writeReviewSettings`).
  The review is refused when the installed `claude` rejects that file
  (`internal/pr/reviewaccept.go:claudeAcceptsReviewSettings`).
- That settings document asks for plan mode, allows read tools and exact
  `gh pr view/diff/checks` rules, denies posting, `curl`, `wget`, `git push`
  and writes, and disables hooks (`internal/pr/allowlist.go`, the `reviewSettings`
  document and `remoteProfile`).
- An OS sandbox blocks writes to the workspace, the git dir and the shared
  Claude temp dirs, and limits network to the PR's own GitHub host
  (`internal/pr/reviewsandbox.go:reviewSandbox`, `reviewDenyWrite`). The
  reviewer's own private temp dir stays writable, so allowed commands can
  still write there.
  Common credential stores are denied to its tools and commands
  (`internal/pr/credentials.go`). Everything else the operator can read, the
  reviewer can read, and what it reads goes to the model provider.
- No forgectl command posts a review. The output stays in the review's
  terminal, or in the findings directory for `pr local`.

### 4. Worker posture has a ceiling, not a sandbox

Workers are full harnesses (ADR-0010, 2026-10-08 amendment): they load the
operator's user settings, allow rules, hooks, MCP servers and plugins, and the
branch's own `.claude/settings.json` and `.mcp.json`. In `auto`, Claude Code's
classifier decides whether a worker can merge or call `gh api`; in other modes
the operator's allow rules do. forgectl does not. What forgectl does set:

- A Claude worker starts in `auto` unless config says otherwise, and in that
  mode every shell command goes to the classifier, not a person
  (`internal/launch/invocation.go:workerClaudeSettings`, ADR-0010).
- A Claude worker's permission mode is capped at `auto`; `dontAsk`,
  `bypassPermissions` and unknown modes are refused
  (`internal/launch/invocation.go:applyWorkerFloor`). The same function caps
  a Codex worker's sandbox at `workspace-write` and approval at `on-request`,
  refuses any harness other than claude, codex or pi, and clears
  `allow_danger` and extra directories (`add_dir`) for every worker. Pi has
  no posture flag, so a Pi worker gets only those last two. A handoff launch
  has the same mode caps (`checkHandoffPosture`).
- A `--read-only` worker gets only Claude Code's `Read`, `Grep` and `Glob`
  tools and no MCP server (`internal/launch/readonly.go`).
- The operator's worker settings file can only take things away from a worker
  (`internal/launch/workersettings.go:parseWorkerSettings`). Taking away can
  still remove protections: turning off a guard plugin turns off its guards.
- The worker environment is an allowlist of variables
  (`internal/launch/invocation.go:workerEnvKeys`).
- `surface launch`, `brief`, `keys`, `close` and `forget` refuse to run inside a
  worker (`internal/cli/surface_worker_guard.go:refuseInDrainWorker`). A worker
  can unset the variable they read.
- Agent-to-agent mail strips control and invisible characters, wraps the body
  in an envelope that says it is not the operator, and blocks peer messages by
  default (`internal/surface/mail/envelope.go:CleanBody`, `Render`,
  `policy.go:Policy.Check`).
- `events` never feeds a session a PR's title, body or comments
  (`internal/events/event.go:Event`).

### 5. forgectl merges only its own credential pull requests

No forgectl command merges a worker's pull request (ADR-0011 is superseded).
`internal/surface/merge` only reads PR state. `creds replace` is the one path
that pushes, merges and deploys, on the operator's `gh` login
(`internal/creds/replace.go`):

- It edits in a scratch checkout of `origin/main` and refuses a change to
  anything but the one encrypted slot (`onlySlotChanged`).
- It asks once before anything leaves the machine. `--yes` skips the question.
- It merges with `--match-head-commit`, only when at least one required check
  exists and all have passed (`standing`, `merge`).
- It runs the repository's own `scripts/creds/verify.sh` and `deploy.sh` from
  `main`. forgectl trusts them not to print a value.

### 6. Only signed workflows run

- A non-builtin workflow is verified before it is parsed
  (`internal/cli/workflow.go:newWorkflowRunCmd`, `internal/bless/verify.go:Verify`).
- The signature covers a tagged sha256 of the file's bytes
  (`internal/bless/envelope.go:TaggedDigest`), made by a presence-gated Secure
  Enclave key (`helper/forgectl-bless-helper/Sources/BlessHelperCore/Enclave.swift:assertPresenceGated`).
- The anchor must be a root-owned regular file that is not group or world
  writable (`internal/bless/trust.go:checkAnchorOwnership`). Missing or bad
  pieces fail closed.
- `${param}` is refused at bless time in the fields that decide what runs, such
  as a run step's command and args
  (`internal/bless/bless.go:CheckGuardedParamRefs`).

### 7. Desk items run as approved, once

ADR-0012 and ADR-0016 cover this in full. Enforcement: the full sha256 is
checked at claim (`internal/desk/claim_unix.go:Desk.Claim`); items open with
`O_NOFOLLOW`, must be regular files with one link; paths resolve through a
pinned directory fd; all item text is rendered through `internal/termsafe`.
`desk run`, the path for an app, refuses agent environments
(`internal/cli/desk_run_unix.go:deskRunRefusal`).

An answer to an ask can be typed into the asking agent's terminal, as one line
of quoted data with shell characters removed (`internal/desk/ask/ask.go:NotifyText`).

### 8. Local web servers

- `docs serve` binds `127.0.0.1:0` by default. Off loopback it requires a
  bearer token, compared in constant time, from a generated value or an
  owner-only `--token-file` (`internal/docscli/docs_serve.go:resolveDocsToken`,
  `internal/httpsrv:BearerToken`). Every request passes a Host allowlist and a
  cross-site check (`internal/httpsrv:HostAllowlist`, `RejectCrossSite`).
  Paths resolve inside the root with `os.Root` and an extension allowlist
  (`internal/docs/security.go:ResolveInRoot`). Markdown HTML is sanitized
  with bluemonday and served under a strict CSP (`internal/docs/render.go`,
  `internal/docs/server.go:SecurityHeaders`).
- `desk serve` refuses any non-loopback address
  (`internal/deskservecli/serve_unix.go:runDeskServe`), needs a key from an
  owner-only file, then an HMAC session cookie (`SameSite=Strict`) and a CSRF
  token on every answer and sign-out (`internal/desk/deskweb`).

### 9. Terminal output

Names, script lines, log tails and other untrusted text are escaped for
control and bidi characters before reaching the terminal
(`internal/termsafe:SafeLine`, `QuoteText`).

### 10. Deletes

- `clean` is a dry run unless `--apply`, which asks first. It skips `.git`,
  symlinks, tracked files and (without `--force`) dirty trees, and re-checks
  each path is inside the workspace before removing it
  (`internal/clean/clean.go:ApplyReport`). Those checks cover the workspace
  scan only. The `--caches` pass runs each tool's own cleanup (`brew cleanup`
  also removes old Cellar versions) and the `--docker` pass runs docker's
  prune commands; each asks first, but neither uses the workspace checks
  (`internal/clean/cache.go:PruneCaches`, `internal/clean/docker.go:PruneDocker`).
- `surface close` removes a worktree only when it is clean and its commits are
  saved, never with `--force`, and never deletes the branch
  (`internal/surface/worker/removal.go:RemovalBlockers`, `RemoveWorktree`).
- `desk prune` is the only command that deletes desk items.

### 11. Surface launch hands an invocation to a terminal manager

`surface` starts a harness inside a terminal manager (`hc`, the only one left)
that forgectl does not trust with the harness's command line.

- The manager is given only a bootstrap that calls back into forgectl
  (`internal/surface/service.go:Service.Launch`, `bootstrapCommand`). The real
  invocation crosses a unix socket in a per-launch `0700` directory owned by
  this user (`internal/surface/rundir.go:NewRunDir`).
- The socket accepts one connection, which must present a single-use nonce
  (`internal/surface/service.go:handshake`,
  `internal/surface/handshake.go:Accept`) and come from this uid, checked
  with the kernel's peer credentials and failing closed
  (`internal/surface/handoff.go:VerifyPeer`).
- A harness binary found only through `PATH` is refused unless the operator
  passes `--allow-path-binary`
  (`internal/surface/policy.go:Policy.AcceptBinary`). A binary named by
  config or env is taken as operator intent, except from a config file someone
  else could write (`internal/config/config.go:BinaryFileError`). Its
  directory is not checked (see Known gaps).
- The nonce guards against accidents only. A same-uid process can learn it
  from argv; the code says so and leaves that out of scope.

### 12. Jobs that run with no one watching

- `schedule` runs the commands declared in `config.toml` from one LaunchAgent
  or systemd timer, with no shell and a fixed `PATH`
  (`internal/schedule/execute.go`, `internal/schedule/agent.go:Path`). It
  refuses a config file that someone else owns or could write
  (`internal/cli/schedule.go:readScheduleJobs`).
- A job marked `destructive` runs its `dry_run` command until `enabled = true`
  (`internal/config/schedule.go:Argv`). forgectl cannot tell whether that
  command deletes anything, or whether an unmarked job does. Jobs are not
  signed or hashed.
- `resume hooks` runs `[[resume.on_update]]` commands from a LaunchAgent when
  `claude` changes version (`internal/resume/hooks.go:runHook`).

## Out of scope

- **A hostile process as the same uid.** It can already read the env files
  and the gh config, and type into the operator's terminal. forgectl's
  env-var identities (`FORGECTL_WORKER`, `FORGECTL_DRAIN_WORKER`), nonces and
  terminal prompts are courtesy checks against mistakes, not walls (ADR-0010,
  ADR-0012).
- **An agent with the operator's identity that sets out to merge or push.**
  ADR-0010 accepts that a worker holds the operator's `gh` login and SSH agent
  and can merge or push to a default branch. Its brief forbids it; only a
  GitHub ruleset on the repository would stop it.
- **What a desk item or workflow sources, calls or downloads.** The hash and
  the signature bind the file's bytes, not the binaries on `PATH` or the
  network.
- **Homebrew and GitHub themselves.** `upgrade` trusts Homebrew's cask
  checksum and does no verification of its own
  (`internal/selfupdate:Upgrade`).
- **Claude Code's own enforcement** of permission modes, settings and
  sandboxing. forgectl writes the configuration; whether the harness honours it
  is outside this repo (**unverified** here).
- **Windows.** Some fd-pinning guarantees and the config-file owner check hold
  only on unix (`internal/env/dir_other.go`, `internal/config/exec_choice_unix.go`).

## Known gaps

Found while reading for this file. One line each; no exploit detail.

- `internal/env/document.go:encodeValue` does not escape backticks in double-quoted values, so a sourced `.env` can run a command substitution.
- `internal/sops/driver.go:setLocked` replaces `EDITOR` only; an inherited `SOPS_EDITOR` may take over the edit (**unverified**, depends on sops version).
- `internal/cli/sops_edit.go:readEditorTarget` checks with `Lstat`, then reads and writes by path, leaving a small race window.
- `internal/exec/sensitive_run.go:buildEnv` passes the sops work-dir path and nonce to every process sops spawns.
- `internal/cli/env.go:resolveSetValue` and `internal/env/env.go:ReadTarget` read with no size cap.
- `internal/cli/config_cmd.go:redactedKeys` hides only `sessions.dsn` and the values of most maps; a credential in any other config string prints in full.
- `internal/docscli/docs_serve.go:docsAuthStartupLine` prints a generated bearer token to stdout, and `docs_open.go` prints a curl line with it, so it can land in transcripts.
- `internal/deskservecli/serve_unix.go:runDeskServe` prints the web key in the banner URL.
- The `desk serve` session cookie also reaches any other server on the same host name, which could replay it until sign-out, rotation or 7 days (cookies ignore ports).
- `internal/cli/desk_asks_remote.go:deskRemoteArgv` puts the asker token in ssh argv.
- `internal/docscli/docs_serve.go:resolveDocsToken` requires no token on a loopback bind, so any local account can read the served docs.
- `docs serve` off loopback is plain HTTP, so its bearer token crosses the network in clear.
- `internal/docs/server.go:handleLocate` resolves symlinks on any client-supplied path before the index lookup.
- `internal/docs/server.go:handleEvents` has no cap on SSE subscribers.
- `internal/desk/deskweb` `secureRequest` trusts `X-Forwarded-Proto` from any loopback peer.
- `internal/cli/external_command.go:runExternalCommand` runs any `forgectl-<verb>` found beside forgectl or on `PATH` with the full environment; `docs`, `sessions` and `desk serve` start their companion binaries the same way, with no signature check.
- `internal/selfupdate:homebrewSafeEnv` clears some `HOMEBREW_*` redirect variables but not all, and `brew` comes from `PATH`.
- `internal/bless/blesser.go:verifyTrust` checks the helper's code signature only when `ExpectedTeamID` is set at build time; source builds trust any sibling helper.
- `helper/forgectl-bless-helper/Sources/BlessHelperCore/Enclave.swift` (sign) shows only the key label in the Touch ID prompt, not the file or digest being blessed.
- `internal/workflow/exec.go:runStep` gives blessed steps the full environment and resolves commands through `PATH`.
- `internal/resume/hooks.go:runHook` runs `[[resume.on_update]]` commands unattended from a LaunchAgent with no check on who can write the config file, unlike `schedule`; `internal/cli/resume_hooks.go:warnWritable` only warns, about the binaries and `PATH` directories.
- `internal/creds/replace.go` `--yes` lets any agent with the operator's identity merge and deploy a credential change with no person asked, and it does not check for a worker.
- `internal/clean/docker.go:dockerPruneArgs` prunes unused docker volumes with no age filter, unlike the other categories (docker offers none; the code documents it, and the run sits behind a confirmation).
- `internal/sandbox/sandbox.go:checkTeardownTarget` checks the directory's name prefix, not that its parent is the temp root.
- `internal/quarantine` deliberately leaves some instruction files (for example `GEMINI.md`, `.github/copilot-instructions.md`) in place.
- `internal/cli/desk_run_unix.go:deskRunRefusedKeys` is a denylist of agent environment markers.
- `internal/launch/invocation.go:workerEnvKeys` passes `SSH_AUTH_SOCK` to workers on purpose, so a worker can use every key the agent holds.
- `internal/launch/invocation.go` `acceptEdits` allow rules admit any `git push`, including to the default branch.
- In a PR review the operator's gh login stays readable to the reviewer, so a prompt injection can read the token (`docs/commands/pr.md` records this as accepted).
- `internal/surface/mail/ledger.go:SelfName` takes sender identity from environment variables.
- `internal/cli/surface_trust.go:checkClaudeFolderTrust` lets a launch proceed when the trust record cannot be read.
- `internal/pr/allowlist.go` allowed git commands can run helpers set in git config; only the sandbox bounds them.
- `internal/projects/github.go:cloneRepo` runs `gh repo clone` with no `ext`/`fd` protocol refusal of its own; the other clone paths carry one (`internal/gitenv:RunRefusing`).
- `internal/sandbox/sandbox.go:SandboxIn` and `internal/creds/replace.go:freshTree` add worktrees without switching off the source repository's hooks or filters.
- `internal/launch/invocation.go:applyWorkerFloor` puts no permission-mode cap on a Pi worker; Pi has no posture flag to cap.
- `internal/surface/policy.go:Policy.AcceptBinary` does not refuse a config- or env-named harness binary under a group- or world-writable directory, where another uid could swap it (recorded residual in the code).
- `internal/cli/surface_hc.go:newHcClient` takes `hc` from `PATH` with no owner, mode or signature check, so whoever can write there can run code as the operator.
- `internal/projects/github.go:cloneRepo` non-bare clones do not run with hooks and filters off (**unverified** whether global hooks fire).

## Keeping this file current

Update it in the change that adds an entry point, a network listener, a new
place a credential is read, or a new thing that runs code unattended. The
`Threat model:` line at the top is the one-line summary; keep it in step.
