## Why

`internal/notify` posts through `terminal-notifier`, a third-party app with its own icon whose click runs a `/bin/sh` string, and falls back to `osascript`, whose banners belong to Script Editor. herdr-app can post its own notifications and is getting a CLI for it (cameronsjo/herdr-app#404): the banner is the app's, and the app handles the click (cameronsjo/forgectl#1626).

## What Changes

- macOS notifications post through `herdr-app do app.notify` first, when `herdr-app` is on PATH and `herdr-app commands` lists `app.notify`. The banner carries the item's tag and the terminal a click shows.
- When herdr-app is missing, does not have the command, or fails (no window open, notifications off, no `{"ok":true}` in the reply), `terminal-notifier` posts, and `osascript` after it, as before.
- An item's banner is removed through both herdr-app (`app.withdraw_notification`) and `terminal-notifier`.
- `desk add` warns when `osascript` posted because the senders before it failed. herdr-app failing with `terminal-notifier` posting is not a warning.
- `osascript` stays. #1626 proposes dropping it; that waits until herdr-app's sender is proven on a Mac.

## Impact

- Surfaces: every macOS notification (`desk add`, the update watcher's restarts), the `desk add` fallback warning.
- Code: `internal/notify`, `internal/cli/{signal.go,desk_signal_unix.go}`.
- Issue: cameronsjo/forgectl#1626. It builds on the `clickable-notifications` change, so archive that one first.
