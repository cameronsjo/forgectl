## REMOVED Requirements

### Requirement: Plugin binaries respect the probe policy
**Reason**: The tmux plugin is removed. The policy carries over to the plugins that remain.
**Migration**: None.

## ADDED Requirements

### Requirement: Plugin help and error frames respect the probe policy
The plugin binaries `forgectl-herdr` and `forgectl-docs` SHALL apply the same probe policy as forgectl to their `--help`, `--version` and error frames: when stdout and stdin are terminals and the policy refuses a background query, they MUST NOT send the OSC 11 or DA1 query. Their frames SHALL use the forgectl palette resolved from `[theme]`, believing fang's detected background only where the policy allows a probe.

#### Scenario: Plugin help under TERM=dumb
- **WHEN** `forgectl-herdr --help` runs on a pty with `TERM=dumb`
- **THEN** the help prints with no `ESC ] 11 ; ?` or `ESC [ c` before it

#### Scenario: Same frames on either path
- **WHEN** `forgectl-herdr --help`, `--version`, a failing command and a silently failing command run once with the probe allowed and once with it refused
- **THEN** each prints the same output and exits with the same code both times
