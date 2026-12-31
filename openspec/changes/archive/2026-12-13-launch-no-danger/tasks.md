## 1. Switch

- [x] 1.1 `InvocationRequest.NoDanger` clears `allow_danger` before posture selection, so every argv builder sees it off
- [x] 1.2 Refuse a `bypassPermissions` profile and bypass flags in the arguments under the switch
- [x] 1.3 `--no-danger` flag and `FORGECTL_LAUNCH_NO_DANGER`, an unreadable value failing closed to on

## 2. Tests and docs

- [x] 2.1 Tests: config on plus switch drops the flag; config off plus switch is unchanged; invalid env value counts as on; refusals; each with a staged break
- [x] 2.2 `docs/commands/launch.md` and `forgectl launch --help`
