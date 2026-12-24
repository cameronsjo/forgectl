## ADDED Requirements

### Requirement: Read-only worker launch
`surface launch --read-only` SHALL require `--surface hc` and `--name`, refuse `--worktree`, and start a claude worker in the repository root with a worker's posture cap, environment, folder-trust check and a ledger row marked `read_only`. It MUST NOT create a worktree, branch or file in the repository. A harness other than claude MUST be refused with exit 2 before a ledger row exists.

#### Scenario: Watch agent
- **WHEN** `surface launch . --surface hc --read-only --name watch --brief @watch.md` runs
- **THEN** the worker runs in the repository root, the hc ledger holds its row, and the repository's worktrees, branches and files are unchanged

#### Scenario: Worktree asked for as well
- **WHEN** `--read-only` is given with `--worktree feat/x`
- **THEN** the launch exits 2 and creates nothing

#### Scenario: Harness that cannot be held to reading
- **WHEN** `--read-only` is given and the harness, by flag or profile, is codex or pi
- **THEN** the launch exits 2 and creates nothing

### Requirement: Read-only worker tools
A read-only worker's only tools MUST be `Read`, `Grep` and `Glob`, no MCP tool SHALL be available, an open editor's included, and its permission mode MUST be no looser than `default`. `[launch.worker] tools` can remove one of the three and MUST NOT add another tool. A worker launch with no worktree MUST be refused when its invocation was not built read-only.

#### Scenario: Injected instruction to write
- **WHEN** text the worker reads has it call `Write`, `Bash` or an MCP tool, and the operator's settings allow all three
- **THEN** no such tool exists in the session and nothing is written

#### Scenario: Tools list names a tool that writes
- **WHEN** `[launch.worker] tools` is `["Bash", "Read"]`
- **THEN** the worker's only tool is `Read`

#### Scenario: Build that can write
- **WHEN** a launch with no worktree gets an invocation that was not built read-only
- **THEN** the worker is not started and its ledger row records the failure

### Requirement: Read-only worker verbs
`surface list`, `close` and `forget` MUST NOT inspect, report or remove a worktree for a read-only worker, even when one exists under its name. `close` SHALL report the worktree as `none` and remove the row. `surface status` MUST exit 2, because the worker has no branch. `surface prune` MUST NOT keep a closed row for a worktree under its name, and `surface brief` SHALL ask for a report of what the worker found, not for a branch, commit or pull request.

#### Scenario: Worktree of the same name
- **WHEN** `surface close watch` runs on a read-only worker and `.claude/worktrees/watch` exists
- **THEN** the terminal is closed, the ledger row is removed, and that worktree is unchanged
