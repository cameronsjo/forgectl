## Why

`forgectl launch` adds `--allow-dangerously-skip-permissions` whenever the config sets `allow_danger`, which makes `bypassPermissions` reachable from the session. There was no way for one launch to turn that off without editing the config (CAM-2422).

## What Changes

- `forgectl launch --no-danger`, a leading forgectl-owned flag, and `FORGECTL_LAUNCH_NO_DANGER`, its environment form, force `allow_danger` off for that launch in every posture.
- The switch only removes: a profile without `allow_danger` builds the same argv.
- It fails closed. A launch under the switch is refused when the profile's `permission_mode` is `bypassPermissions` or the arguments carry a bypass flag. An environment value that is not a recognized boolean counts as on, with a warning.

## Impact

- `internal/launch/invocation.go`: `InvocationRequest.NoDanger`, `applyNoDanger`, `ErrNoDanger`.
- `internal/cli/launch.go`: the `--no-danger` flag, `FORGECTL_LAUNCH_NO_DANGER`, help text.
- The launch usage ledger is unchanged: it records no permission posture by design.
- Not covered: `forgectl resume`, `forgectl surface launch`, and the herdr app.
- Docs: `docs/commands/launch.md`.
- Issue: CAM-2422.
