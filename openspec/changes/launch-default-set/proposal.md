## Why

Changing a launch default — the model, effort, or permission posture every directory inherits — means hand-editing the `[launch.defaults]` table in `config.toml` (via `forgectl launch edit`, which opens `$EDITOR`). There is no write command, so a default change is a manual TOML edit with no validation until the next launch, and nothing catches an invalid effort level or a Claude model id left under an `agy`/`codex` default until something fails to start.

This is the first, smallest step of the "one source in forgectl, generate the rest" direction: give forgectl a validated write path for its own defaults before anything downstream (dotfiles, the Astrolabe palette) is routed through it.

## What Changes

- Add `forgectl launch default set <field> <value>`, writing one field of `[launch.defaults]`: `harness`, `model`, `effort`, or `permission` (which writes `permission_mode`).
- Validate the whole resolved default posture before the write, reusing `launch.DefaultsProfile` + `launch.Profile.Validate` — the same rules `forgectl launch` and `forgectl launch doctor` apply. An unknown effort level, a Claude model id under an `agy`/`codex` default, or an unknown permission mode is refused with exit code 2 and nothing is written.
- Preserve the file: the write is line-based, so comments, commented-out keys, and every other table (`[[launch.project]]`, `[launch.worker]`, declared harnesses) are left untouched. An existing key is replaced in place; a missing key is inserted under the header; a missing section is appended.
- Refuse an unknown field name or an empty value with exit code 2.
- Honor the legacy-migration boundary the other config-mutating verbs (`launch init`, `launch migrate`) honor.

Out of scope, by design — this step keeps the global `[launch.defaults]` table and does not change resolution:

- A per-harness defaults block (so `default set <harness> <knob>` can hold, e.g., an `agy` model independent of the `claude` model). The single global table cannot represent per-harness defaults today; that schema is the next change.
- Codex `approval_policy`/`sandbox` and Pi posture as `permission` targets (they are inert under the global `permission_mode`), and wiring a default change into a running relay session (a default affects new sessions only).

## Capabilities

### Modified Capabilities

- `launch`: add the `forgectl launch default set` write verb over `[launch.defaults]`.

## Impact

- `internal/cli` (`launch_default.go`, `launch.go` command + verb registration), `docs/commands/launch.md`.
