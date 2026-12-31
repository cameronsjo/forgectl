## Why

With a bad `[theme]`, a failing `--json` verb writes the `[theme] ignored` line and then its JSON object to stderr. The agent contract and the docs reader both promise exactly one JSON object there, so a caller that parses all of stderr fails (#1567, item 3).

## What Changes

- forgectl, `forgectl-docs` and `forgectl-herdr` do not print the `[theme] ignored` warning under `--json`.
- Without `--json` the warning is unchanged. `doctor` and `launch doctor` still report a bad `[theme]`, with or without `--json`.

## Capabilities

### Modified Capabilities
- `theme`: when the warning is printed.

## Impact

`internal/cli`, `internal/docscli`, `internal/herdrcli`, `internal/fangsafe` and `docs/configuration.md`. A script that runs only `--json` verbs no longer sees the warning.
