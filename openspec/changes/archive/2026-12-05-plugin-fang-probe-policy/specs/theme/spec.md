## ADDED Requirements

### Requirement: Plugin binaries respect the probe policy
The plugin binaries `forgectl-tmux`, `forgectl-herdr` and `forgectl-docs` SHALL apply the same probe policy as forgectl to their `--help`, `--version` and error frames: when stdout and stdin are terminals and the policy refuses a background query, they MUST NOT send the OSC 11 or DA1 query. Their frames SHALL use the forgectl palette resolved from `[theme]`, believing fang's detected background only where the policy allows a probe.

#### Scenario: tmux menu under TERM=dumb
- **WHEN** `forgectl-tmux` runs with no arguments on a pty with `TERM=dumb`
- **THEN** the refusal prints with no `ESC ] 11 ; ?` or `ESC [ c` before it
- **AND** it exits 1

#### Scenario: Same frames on either path
- **WHEN** `forgectl-tmux --help`, `--version`, a failing command and a silently failing command run once with the probe allowed and once with it refused
- **THEN** each prints the same output and exits with the same code both times
