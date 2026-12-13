## ADDED Requirements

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
- **WHEN** `--brief @handoff.md` without `--worktree` is given with `--surface rex` or `--surface herdr`
- **THEN** the launch exits 2

### Requirement: Handoff failure names the brief
A handoff that fails MUST exit non-zero and print the brief file's absolute path on stderr, so the operator can start the session by hand, and MUST NOT say it did not launch when hc's create may have landed.

#### Scenario: hc refuses the create
- **WHEN** hc refuses a handoff's `hc run`
- **THEN** the launch exits non-zero and stderr names the brief file's path

## MODIFIED Requirements

### Requirement: Launch brief
`--brief <text|@file>` with `--worktree` (files at most 64 KiB) SHALL pass the first brief as the harness's prompt argument after `--`, so nothing is typed into the pane, inside forgectl's launch envelope with the provenance note. Each brief MUST get a random marker recorded in the ledger before sending, and ask the worker to end with a `REPORT <marker>:` line. Without `--worktree`, `--brief` is a handoff launch (Handoff launch). The prompt a pi launch receives MUST NOT start with `@`.

#### Scenario: Brief recorded before start
- **WHEN** a worker launches with `--brief @task.md`
- **THEN** the ledger row holds the brief's marker and the harness receives the brief as its prompt argument

### Requirement: Launch dry run and JSON
`surface launch --dry-run` SHALL run the launch's pre-write checks and print what it would create, creating no worktree, branch, ledger row, or surface and calling no backend, and MUST NOT print the harness path, arguments, environment, or brief. With `--json`, a real launch prints `{"surface","name","target","harness","ref","workspace_id","tab_id","pane_id","terminal_id","worker","handoff"}`, and a worker whose ledger row cannot be completed still prints the object and exits 1.

#### Scenario: Preview creates nothing
- **WHEN** the user runs a worker launch with `--dry-run --json`
- **THEN** a preview object with `dry_run: true` prints and no worktree, branch, or ledger row exists afterwards

#### Scenario: Handoff preview
- **WHEN** the user runs a handoff launch with `--dry-run --json`
- **THEN** the preview carries `handoff.brief` with the brief file's path and no `worker`, and hc is not called
