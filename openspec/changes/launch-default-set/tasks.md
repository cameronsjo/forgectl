## 1. Write command

- [x] 1.1 Add `internal/cli/launch_default.go` with `forgectl launch default set <field> <value>`, a line-based `[launch.defaults]` writer that preserves comments and other tables, and TOML basic-string quoting.
- [x] 1.2 Validate the candidate config with `launch.DefaultsProfile` + `launch.Profile.Validate` inside the locked write, aborting (exit 2) before anything touches disk on an invalid value.
- [x] 1.3 Register `newLaunchDefaultCmd` under `newLaunchCmd` and add `default` to `ownLaunchVerbs`.

## 2. Tests and docs

- [x] 2.1 Unit-test the renderer (`setLaunchDefaultKey`) and the validator (`validateLaunchDefaults`) in `internal/cli/launch_default_test.go`.
- [x] 2.2 Document `launch default set` in `docs/commands/launch.md`.

## 3. Per-harness defaults

- [x] 3.1 Add `[launch.defaults.<harness>]` schema (`LaunchHarnessDefaults` + claude/codex/pi/agy fields + `HarnessDefaults` accessor) in `internal/config`.
- [x] 3.2 Overlay the per-harness block in `internal/launch` resolution — `defaultsProfileWithHome`, `resolveWithWin`, and the `--harness` override — between the top-level scalars and the project block.
- [x] 3.3 Add the `set <harness> <field> <value>` form with a sub-table writer and harness-context validation.
- [x] 3.4 Cover the precedence matrix (default harness, project-block switch, `--harness` override, project-block-wins, no-op) and the writer/validation in tests.
- [x] 3.5 Keep a matched project block's own posture under a `--harness` override, for `launch` and `launch which`.
- [x] 3.6 Add `effort_source` to `launch which --json` and document it.
