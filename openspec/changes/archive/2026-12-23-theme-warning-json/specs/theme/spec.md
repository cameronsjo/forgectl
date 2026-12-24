## MODIFIED Requirements

### Requirement: A bad theme never stops the binary
A rejected `[theme]` section (unknown preset, unknown mode, bad role or bad hex) MUST NOT stop any verb from running. forgectl SHALL fall back to the default palette and report the problem through `doctor` and `launch doctor`. forgectl, `forgectl-docs` and `forgectl-herdr` SHALL each print one `[theme] ignored` warning on stderr, except when `--json` is asked for, where they MUST NOT print it.

#### Scenario: Unknown preset
- **WHEN** `[theme] preset = "neon"` is set and `forgectl status` is run
- **THEN** status runs on the default palette and stderr carries one `[theme] ignored` line

#### Scenario: Bad theme under --json
- **WHEN** `[theme] preset = "neon"` is set and `forgectl-docs list --bogus --json` is run
- **THEN** stderr holds only the one JSON failure object, with no `[theme] ignored` line

#### Scenario: Doctor under --json
- **WHEN** `[theme] preset = "neon"` is set and `forgectl doctor --json` or `forgectl launch doctor --json` is run
- **THEN** the JSON on stdout reports the bad `[theme]` and stderr carries no `[theme] ignored` line
