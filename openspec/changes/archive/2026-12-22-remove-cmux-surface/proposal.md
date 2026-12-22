## Why

herdr-core (`hc`) is the surface forgectl launches agents on. What was left of cmux as a launch target goes.

## What Changes

- **BREAKING** `surface launch --surface cmux`, and `--surface cmux` on a worker verb, are refused as an unknown surface name, and the refusal names `hc`. They were already refused, with a message about plugins.
- **BREAKING** `doctor` no longer has a `cmux` check.
- A saved worker reference naming cmux still decodes, and `surface list` shows it as no longer supported.
- The cmux pane variables stay in the launch strip, the hc scrub and the desk refusal: forgectl can still be run from inside cmux.

## Impact

- Surfaces: `surface launch --surface`, the worker verbs' `--surface`, `surface list` notes, `doctor` rows.
- Docs: `docs/commands/doctor.md`, `docs/commands/launch.md`, `docs/hosts.md`, `docs/herdr.md`, `README.md`, the bundled skill, ADR-0002.
- The doctor spec never named cmux, and the desk spec's cmux scenario is about running inside cmux, so only the surface spec changes.
- Related: cameronsjo/forgectl#1302.
