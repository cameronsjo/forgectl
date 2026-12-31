## ADDED Requirements

### Requirement: Schedule check
`doctor` SHALL carry a `schedule` check. It MUST be `skip` when no job is declared, `fail` naming each job whose last run did not succeed, `warn` when the agent is not installed and loaded, a job is overdue, or no tick has seen a job although the agent is loaded and neither `config.toml` nor the agent has changed for 15 minutes, and `ok` otherwise. A `[schedule]` section that does not validate, or jobs in a `config.toml` others can write, MUST be `fail`.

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
