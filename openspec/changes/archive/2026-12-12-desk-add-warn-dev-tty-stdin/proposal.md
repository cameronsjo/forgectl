## Why

On macOS a command whose stdin is redirected from `/dev/tty` can crash at once when its runtime registers stdin with kqueue (Bun: `EINVAL kqueue`). A desk TTY item already runs on its own pty, so the redirect adds nothing and only risks a failed run after the operator has approved it.

Tracking: CAM-2784 (Linear).

## What Changes

- `forgectl desk add` prints a warning when a script marked `# TTY: yes` (by `--tty` or its own line) redirects a command's stdin from `/dev/tty`. The warning names the line, says the item already has a terminal, and says to drop the redirect unless a pipe, a loop's input or `exec` replaced stdin there.
- The item is still queued, with the same bytes, sha256 and exit code 0.
- The bare presence check `: < /dev/tty` does not warn.

## Capabilities

### New Capabilities

none

### Modified Capabilities

- `desk`: `desk add` warns about a TTY item's stdin redirect from `/dev/tty`.

## Impact

- `internal/desk` (the script check, called when an item is queued), `docs/commands/desk.md`, the `desk add` help and the skill's desk reference.
- User-facing surface: one more `warning:` line on stderr, and one more entry in `warnings[]` with `--json`. No new flag, field or exit code.
- Not in this change: a script in a quoted string (`bash -c '…'`) is not checked, and `add` does not work out whether the script replaced stdin, so a needed redirect inside `while …; done < file` warns too.
