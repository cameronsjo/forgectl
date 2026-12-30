## Why

`forgectl` still carries dead-code orphans from earlier CLI prunes (`internal/procstart`, `internal/surface/worker/statuscache`, `internal/config/herdr`, `internal/herdr` mutation helpers, `internal/proxy` shell helpers, `internal/bench/lifecycle`, `internal/clip` file/image pasteboard helpers, `internal/pr.PostReview`), unspec'd low-value surfaces (`forgectl branch` and `forgectl events unwatch`), and orphaned command specifications (`k8s`, `recipe`, `proxy`, `bench`) whose CLI command groups were removed in earlier prunes while `[proxy] launch_profile` and `[bench] telemetry` remained live on the launch path.

## What Changes

- **BREAKING** Remove `forgectl branch` (`internal/branch`, `internal/cli/branch*.go`) and `forgectl events unwatch`.
- Remove unreachable dead code across `internal/procstart`, `internal/surface/worker/statuscache`, `internal/config` (`[net]`, `[herdr.organize]`, `PruneUpdateLogs`, `UpdateLogDir`, `DockerLastTagPath`), `internal/herdr` (`mutate.go`, `CheckFork`, `Workspaces`, `Tabs`, `TabGet`, `ReadPane`), `internal/proxy` (`proxy.go`, `status.go`), `internal/bench/lifecycle.go`, `internal/clip/file_*.go`, and `internal/pr` (`PostReview`, `tokenscan.go`, `LoadBreadcrumb`).
- Migrate the live `[proxy] launch_profile` and `[bench] telemetry` requirements into `openspec/specs/launch/spec.md`, update `openspec/specs/configuration/spec.md` examples off `[net]`, retire the `k8s`, `recipe`, `proxy`, and `bench` command specs, and remove retired `docs/commands/{k8s,recipe,proxy,bench}.md`.

## Impact

- Surfaces: `forgectl branch` (removed), `forgectl events unwatch` (removed), `docs/commands/{k8s,recipe,proxy,bench}.md` (removed).
- Code: `internal/branch/`, `internal/procstart/`, `internal/cli/`, `internal/config/`, `internal/herdr/`, `internal/proxy/`, `internal/bench/`, `internal/clip/`, `internal/pr/`, `internal/surface/worker/`.
- Specs: `openspec/specs/{launch,configuration}/spec.md`, retired `openspec/specs/{k8s,recipe,proxy,bench}/spec.md`.
- Issue: CAM-3728.
