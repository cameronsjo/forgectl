## MODIFIED Requirements

### Requirement: Reviewer environment
The reviewer's environment SHALL be the calling shell's, with the review's settings applied and then its removals. It MUST NOT name the Claude Code, Codex, pi, herdr-core, herdr, cmux, tmux, Rex or forgectl session it was launched from, or point git at another repository or change what git reads there; `GIT_CONFIG_GLOBAL` is kept on purpose.

#### Scenario: Token in the calling shell
- **WHEN** `GH_TOKEN` is set in the shell that runs `forgectl pr owner/repo#42` for a github.com PR
- **THEN** the reviewer has that `GH_TOKEN`, and no `hc` command line contains it

#### Scenario: Launch from a git alias
- **WHEN** `forgectl pr owner/repo#42` runs with `GIT_DIR` set to another repository
- **THEN** the reviewer's environment holds no `GIT_DIR`

#### Scenario: Operator's own git configuration
- **WHEN** `GIT_CONFIG_GLOBAL` is set in the calling shell
- **THEN** the reviewer has it, because it names the operator's own file and not one from the PR

#### Scenario: Launch from an hc terminal
- **WHEN** the calling shell holds `OSC7577_TOKEN`, `HC_SESSION` and `FORGECTL_SESSIONS_DSN`
- **THEN** the review starts on the core `HC_SESSION` selects, and the reviewer has none of the three

## ADDED Requirements

### Requirement: Reviewer model access
The Claude reviewer SHALL keep the caller's variables that pick a model provider, sign in to it, or get requests through a company gateway or proxy. For each credential-path variable `docs/commands/pr.md` lists, the file or folder it names MUST be denied to the reviewer's tools and commands, and the variable MUST be unset when its path cannot be denied. A review setting MUST win over any kept variable.

#### Scenario: Foundry configured through variables
- **WHEN** `CLAUDE_CODE_USE_FOUNDRY` is set in the calling shell
- **THEN** the Claude reviewer has it

#### Scenario: Client certificate login
- **WHEN** `CLAUDE_CODE_CLIENT_CERT` and `CLAUDE_CODE_CLIENT_KEY` name absolute paths in the calling shell
- **THEN** the Claude reviewer has both, and its settings deny reading the key file

#### Scenario: Key path that cannot be denied
- **WHEN** `CLAUDE_CODE_CLIENT_KEY` is a relative path
- **THEN** the Claude reviewer does not have it
