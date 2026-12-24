## Context

On 2026-12-24 herdr-app's default branch has no `app.notify`. What follows comes from its CLI source (`src/control.rs`, `src/commands.rs`) and the reply cameronsjo/herdr-app#404 specifies.

## Decisions

### Ask for the command list first

`herdr-app commands` prints the command list without an open window. forgectl posts through herdr-app only when `app.notify` is in it. Without this, every notification on a herdr-app from before #404 would fail once and report a failure nobody can fix. The cost is one more short exec for each notification.

### Arguments go as one JSON object

#1626 names `--title` and `--body` flags. herdr-app reads a flag's value as JSON when it parses as JSON, so an item called `42` would arrive as a number. It also accepts one JSON object, where a string stays a string.

### Only `{"ok":true}` counts as posted

An exit of 0 without it falls through to `terminal-notifier`. The worst case is two banners, never none. #404 requires an error when macOS does not allow the app's notifications.

### An equal share of the deadline for each sender

Each sender gets an equal part of the time left for those still to run, so one that hangs leaves the rest time. `signalTimeout` goes from 2 s to 3 s, which keeps about a second for each of three senders. The other desk signal calls keep 2 s.

### Remove asks both senders

A banner does not record who posted it: herdr-app may have been closed when an item was queued and open when it runs. A sender that hangs is asked once per process, so running many items does not wait on it for each one.

### osascript stays for now

It is the only sender on a machine with neither herdr-app nor `terminal-notifier`.
