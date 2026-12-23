# Contributing to forgectl

Agent-facing working notes (build, lint, the docs reader, review) live in
[AGENTS.md](AGENTS.md), and release mechanics in
[docs/RELEASING.md](docs/RELEASING.md). This file collects the gotchas a
human contributor hits outside those.

## Local development loop

These are the commands [CI](.github/workflows/ci.yml) runs, in its order. Run
them from the repo root before you push. If one fails here, it fails in CI.

```sh
go build ./...
go vet ./...
GOOS=windows go vet ./...
GOOS=freebsd go vet ./...
FORGECTL_REQUIRE_SOPS_INTEGRATION=1 FORGECTL_REQUIRE_RG=1 go test ./...
gofmt -l .   # must print nothing
scripts/openspec.sh validate --all --strict --no-interactive   # needs Node >= 20.19
```

- **Vet for other platforms.** Windows and FreeBSD are not release targets,
  but CI vets for both. Vet type-checks test files, which `go build` skips. A
  unix-only syscall or a platform-specific fixture in an untagged test file
  fails only these two steps.
- **The test tools.** Some tests drive real binaries: `rg`
  (ripgrep), and `sops` plus `age`/`age-keygen`. CI pins sops v3.13.3 and age
  v1.2.1. Without a tool, its tests SKIP and the package still reports `ok`.
  Each `FORGECTL_REQUIRE_*` variable makes a missing tool a failure instead,
  which is how CI runs. Drop a variable only if you do not have that tool and
  accept that its tests did not run.
- **python-dotenv.** `TestEncodeValue_PythonDotenvReadsTheValue` in
  `internal/env` loads what `env set` writes with a real python-dotenv. CI has
  none, so it SKIPs there. After changing how a value is quoted, run it with
  `FORGECTL_REQUIRE_PYTHON_DOTENV=1 FORGECTL_PYTHON=<venv>/bin/python`.
- **Speed.** The full `go test ./...` takes a few minutes. While iterating,
  test only the package you are changing (`go test ./internal/<pkg>`), and run
  the whole suite before you push.
- **macOS.** CI also runs `go test -v ./...` on macOS with the same
  `FORGECTL_REQUIRE_*` variables, because some tests run only on Darwin.

### Lint

CI pins golangci-lint **v2.13.1**. To run that exact version without
installing it:

```sh
git fetch origin main   # .golangci.yml compares against origin/main
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.13.1 run
```

`go run` builds the linter with your local Go toolchain. A prebuilt
golangci-lint built with an older Go fails on this module with a message like
"go1.25 … lower than targeted 1.26.8". Building it this way avoids that. The
first run takes about 30 seconds to build, and later runs use the cache.
If your local Go is a newer minor release than the pinned golangci-lint
supports, the run can fail with misleading `typecheck` errors instead. A later
patch release of a supported minor is fine; the minor version is the trigger.
In that case prefix the command with `GOTOOLCHAIN=go1.26.8` (the version in
go.mod's `go` line).
`.golangci.yml` sets `new-from-rev: origin/main`, so the linter reports only
new findings. A stale or missing `origin/main` gives a wrong result, so fetch
it first.

### Swift helper

If you change `helper/forgectl-bless-helper`, CI also runs `swift build` and
`swift test` in that directory on macOS:

```sh
cd helper/forgectl-bless-helper
swift build
swift test
swift package reset   # remove .build before running the Go tests again
```

Run `swift package reset` when you finish. `swift build` leaves symlinked
directories under `.build/`, and `TestModuleTreeHidesNoGoSource` in
`internal/exec` fails on them. CI never hits this because the Swift job runs
on a separate runner.
