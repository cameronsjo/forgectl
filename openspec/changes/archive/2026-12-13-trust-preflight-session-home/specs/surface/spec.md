## MODIFIED Requirements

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
