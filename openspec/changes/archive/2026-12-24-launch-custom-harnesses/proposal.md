## Why

`forgectl launch` and `forgectl surface launch` start only `claude`, `codex` and `pi`. Any other agent CLI, such as Antigravity's `agy`, needs a shell alias to get a per-project posture, and a new one needs a forgectl release.

Tracking: cameronsjo/forgectl#1543.

## What Changes

- New `[launch.harnesses.<name>]` tables in config.toml declare a harness: its binary, the arguments it always gets, how `model`, `effort`, `add_dir` and `permission_mode` become arguments, and which subcommands and print flags get less or no posture.
- `harness = "<name>"` in `[launch.defaults]` or a `[[launch.project]]` block, and `surface launch --harness <name>`, accept a declared name.
- A permission mode the harness does not map refuses the launch, so a stricter mode is never dropped silently.
- `launch which`, `launch doctor`, `forgectl config` and launch statistics know about declared harnesses.

Not in this change: a built-in `agy` adapter (the docs carry a config for it), and workers or `--brief` handoffs on a declared harness.

## Capabilities

### Modified Capabilities

- `launch`: declared harnesses.
- `surface`: `--harness` takes a declared harness for a plain launch.

## Impact

- `internal/config`, `internal/launch`, `internal/cli`, `internal/surface/policy.go`, `docs/commands/launch.md`, `docs/herdr.md`, `README.md`.
