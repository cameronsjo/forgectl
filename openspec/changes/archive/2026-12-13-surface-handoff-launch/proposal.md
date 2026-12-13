## Why

`forgectl surface launch` takes `--brief` only with `--worktree`, which is worker mode: a new branch, a worktree, a ledger row and the REPORT contract. An operator who wants to hand a piece of work to an interactive session in a folder that already exists, and drive that session themselves, has no launch for it. The chief-of-staff skill's handoff (the other half of CAM-2556, in another repository) needs one.

Tracking: Linear CAM-2556 (the forgectl part).

## What Changes

- `surface launch <dir> --surface hc --name <slug> --brief @<file> [--parent <terminal>] [--herdr-space <id>]`, with no `--worktree`, is a handoff launch: the plain interactive launch with the brief file's text, as written, as the harness's first prompt.
- A handoff has no worker contract: no worktree, branch, ledger row, mail registration, REPORT marker, launch envelope, provenance note, worker posture floor or worker settings.
- Every check a plain interactive launch runs applies unchanged: target resolution, hc's name rules, the binary policy, the settings root and `--here`, and the folder-trust preflight. None is loosened.
- A handoff runs under hc only (`hc run --bg`), so it never takes focus from the operator's pane. `--surface herdr`, `cmux` and `tmux` keep their legacy-surface refusal; `--surface rex` is refused for a handoff.
- A handoff is refused when its interactive profile is looser than a worker's cap (claude above `auto`, codex above `workspace-write` / `on-request`): its first turn runs at once with nobody watching (review of #1639).
- A handoff that fails exits non-zero and prints the brief file's absolute path on stderr, saying whether hc's create may have landed.
- `--parent` and `--herdr-space` place a handoff's hc terminal as they place an hc worker; a plain launch still refuses them.
- `--dry-run` prints `handoff_brief=<path>`, and `--json` (preview and result) carries `handoff: {brief}`.
- `launch.InvocationRequest` gains `Handoff`, which lets a non-worker build take a prompt and applies the handoff posture ceiling.

## Capabilities

### Modified Capabilities

- `surface`: a new handoff launch; the launch brief and dry-run/JSON requirements name it.

## Impact

- `internal/launch/invocation.go`: `Handoff` on the request.
- `internal/cli/surface.go`, `internal/cli/surface_handoff.go`, `surface_dryrun.go`, `surface_launch_json.go`.
- Tests in `internal/launch` and `internal/cli`.
- `docs/herdr.md` § Handoff launches, `README.md`, `surface launch --help`.
