## Why

Browsers send the `desk serve` session cookie to every port on its host, so another server there can hold a copy that works until it expires. Nothing ended one session early. Links that showed their own URL hid a look-alike Unicode host, and a `desk ui` left open kept a replaced log's asks on screen (cameronsjo/forgectl#1396).

## What Changes

- The desk page has a Sign out button. The server records the session's hash in `asks/web.signouts` and refuses that cookie from then on, across restarts and on every server of the desk.
- A link on the page that shows its own URL also shows its host in punycode when the two differ. The terminal view already did this.
- `desk ui` starts over when the asks log is moved aside or replaced by a shorter one.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `desk`: web sign-out, link hosts, and a replaced asks log.

## Impact

- `internal/desk/deskweb`, `internal/tui/desk_asks.go`.
- Not in this change: archiving the asks log, `desk watch --responses` on a replaced log, and the text of the log-full error. They need files that open pull requests are changing.
