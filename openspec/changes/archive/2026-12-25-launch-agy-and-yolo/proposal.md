## Why

`forgectl launch` and `forgectl surface launch` support `claude`, `codex`, and `pi` as built-in harnesses, while Antigravity's `agy` CLI still has to be hand-declared in `[launch.harnesses.agy]`. Operators also have no single flag on `forgectl launch` or `forgectl surface launch` to opt an interactive launch into full permission bypass without editing `config.toml` or typing each harness's native bypass flag.

## What Changes

- Promote `agy` to a built-in harness alongside `claude`, `codex`, and `pi`, with binary resolution order `FORGECTL_AGY_BIN` → `[launch.defaults] agy_binary_path` → `agy` on `PATH` (including file-trust and legacy-migration handling).
- Add `internal/launch/agycli.go` mapping `permission_mode` to `agy` flags (`--sandbox` with `--mode plan`, `--mode accept-edits`, or `--mode auto`; `--sandbox` alone for `default`/`manual`/empty; `--dangerously-skip-permissions` with no `--sandbox` for `bypassPermissions`), refusing `dontAsk` and Claude-only shorthand model aliases, keeping print mode (`-p`, `--print`, `--prompt`) minimal, and passing administrative subcommands and `-h`/`--help`/`-v`/`--version` through byte-clean.
- Add leading `--harness <name>` (and `--harness=<name>`) and `--yolo` flags on `forgectl launch`, `--harness <name>` on `forgectl launch which`, and `--yolo` on interactive `forgectl surface launch`.
- Make `--yolo` elevate interactive launches to full bypass per harness (`claude`/`agy` → `bypassPermissions`, `codex` → `danger-full-access` + `never`, `pi` → no-op, declared harness → `bypassPermissions` validated against `permission_modes`), while failing closed under `--no-danger` / `FORGECTL_LAUNCH_NO_DANGER`, `allow_danger = false`, worker launches, and handoff launches.
- Admit `BinaryAgyEnv`/`BinaryAgyConfig` in `surface.Policy.AcceptBinary` and `agy` in `hcadapter.ValidAgentKind`, while refusing `agy` for coordinator workers and `--brief` handoffs before any worktree or ledger row is created.
- Move `[launch.harnesses.<name>]` examples and tests off `agy` since `agy` is now built in.

## Capabilities

### Modified Capabilities

- `launch`: built-in `agy` harness, leading `--harness` and `--yolo` flags on `forgectl launch`, and `--harness` on `forgectl launch which`.
- `surface`: interactive `--harness agy`, `agent.kind=agy`, and interactive `--yolo` flag with fail-closed refusals.

## Impact

- `internal/config`, `internal/launch`, `internal/surface`, `internal/surface/hcadapter`, `internal/attention`, `internal/cli`, `docs/commands/launch.md`.
