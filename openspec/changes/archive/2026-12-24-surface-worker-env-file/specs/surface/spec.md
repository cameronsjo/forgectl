## ADDED Requirements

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
