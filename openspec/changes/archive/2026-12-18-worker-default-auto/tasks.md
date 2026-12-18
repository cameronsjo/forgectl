## 1. Worker posture

- [x] 1.1 Probe that Claude Code honors `autoMode.classifyAllShell` from `--settings`
- [x] 1.2 Built-in claude worker mode `auto`
- [x] 1.3 `autoMode.classifyAllShell: true` in every claude worker's `--settings`, kept through the operator file, MCP and role merges

## 2. Tests and docs

- [x] 2.1 Tests: built-in posture, launcher ceiling, settings JSON, merged settings; each red before the change
- [x] 2.2 ADR-0010 amendment, `docs/herdr.md`, `docs/commands/launch.md`, `launch init` template
