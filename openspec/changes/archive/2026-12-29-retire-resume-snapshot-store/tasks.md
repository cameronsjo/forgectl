## 1. Direct `/clear` transcript discovery and snapshot store retirement

- [x] 1.1 Discover exited `/clear` transcripts directly from `~/.claude/projects` in `resume.Scan` and `lookupID`, and move parked-session resume unmarking into `Scan`, `lookupID`, and `forgectl resume`
- [x] 1.2 Remove `internal/resume/{snapshot,store,tasks,deletions,deletions_test,prune}.go` and `doctor`'s `checkResumeTasks`, while retaining `forgectl resume snapshot [--quiet]` as a hidden exit-0 no-op
- [x] 1.3 Guard `herdr` 0.9 binary availability in `resume restart` so missing `herdr` 0.9 or failed pane lists with zero `HERDR_PANE_ID` sessions fail honestly instead of reporting `OutcomeOK`

## 2. `hcadapter` readiness memoization and `surface list` prefilter

- [x] 2.1 Memoize `ForWorker` core socket checks and `hc server status --json` readiness on `*hcadapter.Adapter`, and add singleflight `hc ls --all --json` prefiltering for `surface list` while keeping `StageClosed` row probes

## 3. Specification and validation

- [x] 3.1 Archive `retire-resume-snapshot-store` delta into `openspec/specs/resume/spec.md` and run strict OpenSpec validation and test suites
