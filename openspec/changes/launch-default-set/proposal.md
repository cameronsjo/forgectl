## Why

Changing a launch default — the model, effort, or permission posture every directory inherits — means hand-editing the `[launch.defaults]` table in `config.toml` (via `forgectl launch edit`, which opens `$EDITOR`). There is no write command, so a default change is a manual TOML edit with no validation until the next launch, and nothing catches an invalid effort level or a Claude model id left under an `agy`/`codex` default until something fails to start.

This is the first, smallest step of the "one source in forgectl, generate the rest" direction: give forgectl a validated write path for its own defaults before anything downstream (dotfiles, the Astrolabe palette) is routed through it.

## What Changes

- Add `forgectl launch default set <field> <value>`, writing one field of `[launch.defaults]`: `harness`, `model`, `effort`, or `permission` (which writes `permission_mode`).
- Add the per-harness form `forgectl launch default set <harness> <field> <value>`, writing a `[launch.defaults.<harness>]` block so claude, codex, pi and agy carry independent `model`/`effort`/`permission` defaults from one config. For claude/agy `permission` writes `permission_mode`; for codex it writes `approval_policy`; pi (which manages its own posture) takes only `model`.
- Resolve `[launch.defaults.<harness>]` between the top-level `[launch.defaults]` scalars and the `[[launch.project]]` block, for the harness that actually launches — whether it is the default harness, a project-block harness, or a `--harness` override. A config with no per-harness block resolves exactly as before.
- Report in `forgectl launch which --json` whether the effort was configured or derived from the model (`effort_source`), so a consumer can copy only a level someone chose.
- Validate the whole resolved default posture before the write, reusing `launch.DefaultsProfile` + `launch.Profile.Validate` — the same rules `forgectl launch` and `forgectl launch doctor` apply. An unknown effort level, a Claude model id under an `agy`/`codex` default, or an unknown permission mode is refused with exit code 2 and nothing is written.
- Preserve the file: the write is line-based, so comments, commented-out keys, and every other table (`[[launch.project]]`, `[launch.worker]`, declared harnesses) are left untouched. An existing key is replaced in place; a missing key is inserted under the header; a missing section is appended.
- Refuse an unknown field name or an empty value with exit code 2.
- Honor the legacy-migration boundary the other config-mutating verbs (`launch init`, `launch migrate`) honor.

Out of scope, by design:

- Codex `sandbox` and Pi `provider` as `default set` fields (reachable by editing config.toml; the common posture knobs — model, effort, permission/approval — are covered), per-harness defaults for a declared `[launch.harnesses.<name>]` harness (the four built-ins have slots), and wiring a default change into a running relay session (a default affects new sessions only).

## Capabilities

### Modified Capabilities

- `launch`: add the `forgectl launch default set` write verb over `[launch.defaults]`.

## Impact

- `internal/config` (per-harness schema), `internal/launch` (resolution overlay), `internal/cli` (`launch_default.go`, `launch.go`), `docs/commands/launch.md`.
