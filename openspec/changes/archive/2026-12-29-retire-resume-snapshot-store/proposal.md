## Why

`forgectl resume snapshot` and its per-session JSON task-rescue store (`internal/resume/{snapshot,store,tasks,deletions,prune}.go` plus `doctor`'s `resume tasks` check) carried ~1,650 lines of code and added a 2,500+ file `LoadAll` directory read to every `forgectl resume ls` scan, even though Claude Code persists `/rename` titles in transcripts (`custom-title`) and retains per-session task JSON files across normal exits. Discovering `/clear` transcripts directly from `~/.claude/projects` removes the last dependency on the store while keeping `resume snapshot [--quiet]` as a hidden exit-0 no-op for running sessions.

Additionally, `resume restart --outdated` reported `OutcomeOK` when `herdr` 0.9 was absent on Astrolabe/`hc` hosts, and `surface list` spawned `2N` `hc` processes across closed rows.

## What Changes

- Discover exited `/clear` transcripts absent from `history.jsonl` directly from `~/.claude/projects/<slug>/<id>.jsonl` in `resume.Scan` and `ExactID` lookup, skipping 0-turn ghost stubs with no recorded working directory.
- Retire the `resume snapshot` task-rescue store, task write-back, deletion tracking, store pruning, and `doctor`'s `resume tasks` check, while keeping `parked.go` intact and unmarking parked sessions on direct `forgectl resume <id>` and when `Scan` observes a new live process running the session.
- Keep `forgectl resume snapshot [--quiet]` registered as a hidden silent exit-0 no-op for legacy Stop hooks still loaded in running Claude Code processes.
- Report an explicit error from `resume restart --outdated` when `herdr` 0.9 is not installed or its pane list fails with no `HERDR_PANE_ID` sessions.
- Memoize `ForWorker` core checks and `hc server status --json` readiness on `*hcadapter.Adapter`, and prefilter multi-row `surface list` probes with a single `hc ls --all --json` call while preserving `Probe` on `StageClosed` rows.

## Impact

- Surfaces: `forgectl resume snapshot` becomes a hidden silent exit-0 no-op; `forgectl doctor` drops the `resume tasks` row.
- Code: `internal/resume/`, `internal/cli/{resume.go,resume_park.go,surface_list.go}`, `internal/doctor/`, `internal/surface/hcadapter/`.
- Specs: `openspec/specs/resume/spec.md`.
- Issue: CAM-3729.
