## 1. Write command

- [x] 1.1 Add `internal/cli/launch_default.go` with `forgectl launch default set <field> <value>`, a line-based `[launch.defaults]` writer that preserves comments and other tables, and TOML basic-string quoting.
- [x] 1.2 Validate the candidate config with `launch.DefaultsProfile` + `launch.Profile.Validate` inside the locked write, aborting (exit 2) before anything touches disk on an invalid value.
- [x] 1.3 Register `newLaunchDefaultCmd` under `newLaunchCmd` and add `default` to `ownLaunchVerbs`.

## 2. Tests and docs

- [x] 2.1 Unit-test the renderer (`setLaunchDefaultKey`) and the validator (`validateLaunchDefaults`) in `internal/cli/launch_default_test.go`.
- [x] 2.2 Document `launch default set` in `docs/commands/launch.md`.
