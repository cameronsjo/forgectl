## ADDED Requirements

### Requirement: Schedule check with no agent support
On a system where no agent can be installed, the `schedule` check MUST NOT name `schedule install`. It SHALL still `warn` of an overdue job, and of a job no tick has seen although `config.toml` has not changed for 15 minutes, with a hint naming `forgectl schedule tick`.

#### Scenario: Overdue with no agent support
- **WHEN** a job is overdue on a system with neither launchd nor systemd support
- **THEN** the `schedule` check is `warn`, names the job, and its hint is to run `forgectl schedule tick` from the user's own scheduler

## MODIFIED Requirements

### Requirement: Schedule check
`doctor` SHALL carry a `schedule` check. It MUST be `skip` when no job is declared, `fail` naming each job whose last run did not succeed, `warn` when an agent could be but is not installed and loaded, a job is overdue, or no tick has seen a job although the agent is loaded and neither `config.toml` nor the agent has changed for 15 minutes, and `ok` otherwise. A `[schedule]` section that does not validate, or jobs in a `config.toml` others can write, MUST be `fail`.

#### Scenario: Last run failed
- **WHEN** the job `prune-notes` last exited 3
- **THEN** the `schedule` check is `fail`, names `prune-notes` and its exit code, and its hint names `forgectl schedule log prune-notes`

#### Scenario: Nothing declared
- **WHEN** `config.toml` declares no job
- **THEN** the `schedule` check is `skip`

#### Scenario: Overdue
- **WHEN** a job's slot passed more than 15 minutes ago and it has not started
- **THEN** the `schedule` check is `warn` and names the job

#### Scenario: Never seen
- **WHEN** a job was declared an hour ago, the agent has been loaded for longer, and no tick has recorded the job
- **THEN** the `schedule` check is `warn` and names the job
