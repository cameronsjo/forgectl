## Why

The folder-trust preflight read the default claude and codex accounts under forgectl's own home, while the session reads them under the `HOME` it gets. A profile or injected env that changes `HOME` made the check read another account's trust list. The printed fix commands also passed Unicode format characters (bidi controls and the like) through as a shell word, so the line shown could read differently from what the shell runs.

Tracking: CAM-2525 (forgectl#1602).

## What Changes

- The claude and codex trust checks, plain and worker, read the default account under the home the session gets (`HOME`, or `USERPROFILE` on Windows, where the harnesses read it) when it is absolute, else forgectl's own, as the pi check already did.
- `shellQuote` refuses Unicode format characters (Cf) and line or paragraph separators (Zl, Zp). The printed fix commands fall back to termsafe's escaped quoting; a desk command typed into a pane with such a directory is refused.
- The `.agents/skills` ancestor-walk tests run against a stand-in stat, so a `.agents/skills` above the host's temp dir cannot flip them.

- pi's `trust.json` keys match as pi 1.7.0's `pathsEqual` (`utils/paths.js`) matches them: on Windows after `path.win32.resolve` and lower-casing, so a key with forward slashes, a trailing separator or another letter case names the same folder; elsewhere after cleaning, case kept.

Not changed: a relative `PI_CODING_AGENT_DIR` still reads as unknown and refuses nothing.

## Capabilities

### Modified Capabilities

- `surface`: the folder trust preflight's default-account home.

## Impact

- `internal/cli/surface_trust.go`, `internal/cli/surface_trust_pi.go`, `internal/cli/surface_worker.go`, `internal/cli/desk_layout.go`, their tests, `docs/herdr.md`.
