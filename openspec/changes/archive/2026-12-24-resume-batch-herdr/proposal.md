## Why

After a reboot or a terminal restart several Claude Code sessions need to come back at once. `forgectl resume` picks one session and replaces its own process with claude, so getting back 4 to 6 sessions means opening a tab and running it again for each one.

Tracking: cameronsjo/forgectl#1533.

## What Changes

- The interactive picker is a multi-select. Space toggles a session and Enter confirms. Enter with nothing toggled resumes the row under the cursor, as before.
- `forgectl resume` takes several filters. Each must match a session.
- Two or more sessions, or any number with the new `--herdr` flag, each open in their own herdr-app tab, in the session's folder. The tab runs `forgectl resume <id>` with the caller's `--keep-permission-mode`, `--fork` and `--no-danger`.
- One session without `--herdr` still replaces the process.
- Two arguments before `--` used to be refused with exit 2. They are now two filters.

Not in this change: restoring the tabs of a reboot (`resume restore`, cameronsjo/forgectl#1535), and herdr 0.9, which has no `tab.new`.

## Capabilities

### Modified Capabilities

- `resume`: several filters, a multi-select picker, and opening sessions in herdr-app tabs.

## Impact

- `internal/cli/resume.go`, `internal/cli/resume_picker.go`, `internal/cli/resume_herdr.go`, `internal/herdr/app.go`, `docs/commands/resume.md`, `README.md`.
- `--herdr` needs herdr-app on PATH with its window open. Nothing else in `resume` does.
