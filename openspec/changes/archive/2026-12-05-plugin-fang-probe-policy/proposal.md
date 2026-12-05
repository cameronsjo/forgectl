## Why

Under `TERM=dumb`, `forgectl-tmux` wrote the OSC 11 and DA1 background queries twice before its refusal, because the plugin binaries called `fang.Execute` directly and only `forgectl` itself went through the probe policy (cameronsjo/forgectl#1152, #546). Tracking: Linear CAM-2432.

## What Changes

- The probe policy and the probe-free fang run move from `internal/cli` to a shared package, `internal/fangsafe`.
- `forgectl-tmux`, `forgectl-herdr` and `forgectl-docs` render `--help`, `--version` and error frames through it, with the forgectl palette resolved from `[theme]`, so they send no background query where the policy refuses one.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `theme`: the probe policy for help and error frames covers the plugin binaries.

## Impact

- `internal/fangsafe` (new), `internal/cli/fang_noprobe.go`, `internal/tmuxcli`, `internal/herdrcli`, `internal/docscli`.
- The plugin binaries' help and error frames now use the forgectl palette instead of fang's default colors.
