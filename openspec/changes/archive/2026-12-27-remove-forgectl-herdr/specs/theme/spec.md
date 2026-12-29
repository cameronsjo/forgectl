## MODIFIED Requirements

### Requirement: A bad theme never stops the binary
A rejected `[theme]` section (unknown preset, unknown mode, bad role or bad hex) MUST NOT stop any verb from running. forgectl SHALL fall back to the default palette and report the problem through `doctor` and `launch doctor`. forgectl and `forgectl-docs` SHALL each print one `[theme] ignored` warning on stderr, except when `--json` is asked for, where they MUST NOT print it.

#### Scenario: Unknown preset
- **WHEN** `[theme] preset = "neon"` is set and `forgectl status` is run
- **THEN** status runs on the default palette and stderr carries one `[theme] ignored` line

#### Scenario: Bad theme under --json
- **WHEN** `[theme] preset = "neon"` is set and `forgectl-docs list --bogus --json` is run
- **THEN** stderr holds only the one JSON failure object, with no `[theme] ignored` line

#### Scenario: Doctor under --json
- **WHEN** `[theme] preset = "neon"` is set and `forgectl doctor --json` or `forgectl launch doctor --json` is run
- **THEN** the JSON on stdout reports the bad `[theme]` and stderr carries no `[theme] ignored` line

### Requirement: Plugin help and error frames respect the probe policy
The plugin binary `forgectl-docs` SHALL apply the same probe policy as forgectl to its `--help`, `--version` and error frames: when stdout and stdin are terminals and the policy refuses a background query, it MUST NOT send the OSC 11 or DA1 query. Its frames SHALL use the forgectl palette resolved from `[theme]`, believing fang's detected background only where the policy allows a probe.

#### Scenario: Plugin help under TERM=dumb
- **WHEN** `forgectl-docs --help` runs on a pty with `TERM=dumb`
- **THEN** the help prints with no `ESC ] 11 ; ?` or `ESC [ c` before it

#### Scenario: Same frames on either path
- **WHEN** `forgectl-docs --help`, `--version`, a failing command and a silently failing command run once with the probe allowed and once with it refused
- **THEN** each prints the same output and exits with the same code both times
