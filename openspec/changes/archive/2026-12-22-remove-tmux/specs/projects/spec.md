## MODIFIED Requirements

### Requirement: Headless selector contract
`clone` and `worktree` SHALL show an interactive picker when stdin and stdout are both terminals. `projects` and `projects pick` SHALL show one, drawn on stderr, when stdin and stderr are both terminals. Without those terminals an ambiguous selection MUST print one sanitized display identity per candidate and exit 1 rather than guessing: `clone` and `worktree` on stdout, `projects` and `projects pick` on stderr.

#### Scenario: Ambiguous pick in a pipe
- **WHEN** `forgectl projects pick app` matches several projects and there is no terminal
- **THEN** each candidate is printed on stderr, stdout stays empty, and the command exits 1

#### Scenario: Ambiguous clone in a pipe
- **WHEN** `forgectl projects clone app` matches several projects and stdout is not a terminal
- **THEN** each candidate is printed on stdout and the command exits 1

## ADDED Requirements

### Requirement: Pick prints a path
`projects pick [query]`, and a bare `projects`, SHALL print the chosen project's folder and a newline on stdout, and nothing else, cloning the project first when it is not checked out. A query that names one project MUST print it without a picker. Clone progress and notes MUST go to stderr.

#### Scenario: Captured by a shell
- **WHEN** the operator runs `cd "$(forgectl projects pick)"` in a terminal and chooses a project
- **THEN** the picker is drawn on the terminal and the shell changes to that project's folder

#### Scenario: Unique name that is not cloned
- **WHEN** `forgectl projects pick app` matches one project that is not checked out
- **THEN** it is cloned, the clone note is on stderr, and stdout is its folder alone
