## Why

Review of the first `schedule` release (#1811) left five gaps. A block pasted from `import` with an argument still withheld runs live with the marker as that argument. `schedule run` prints raw job output, though `schedule log` escapes and withholds the same text. The help promises more than the credential matching can do. `doctor` tells a system that cannot have an agent to install one. An `at` time the clocks skip in spring can run an hour early, or on the wrong day.

Tracking: cameronsjo/forgectl#1542.

## What Changes

- **Validation** refuses a `command` or `dry_run` element that holds `[redacted-arg]`.
- **`schedule run`** prints a job's output a line at a time, as `schedule log` shows it. The log file is unchanged.
- **Help** for `list` and `import` says that hiding passwords is best effort. The patterns stay as they are.
- **`doctor`**, where no agent can be installed, still reports overdue and never-seen jobs, and names `schedule tick`.
- **An `at` time the clocks skip** runs at the first time after the gap.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `schedule`: validation, `run` output, skipped local times, help text.
- `doctor`: the `schedule` check on a system with no agent support.

## Impact

- A config that already holds `[redacted-arg]` stops every job until it is fixed.
- `schedule run` shows a line once it is complete, so a progress line appears when it ends.
- Docs: `docs/commands/schedule.md`, `docs/commands/doctor.md`.
