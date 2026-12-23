#!/usr/bin/env bash
# Fast local subset of CI (.github/workflows/ci.yml): the build-test job's
# commands plus the lint job's golangci-lint run. CI stays the authority with
# its pinned tools; this script is what a session or a Stop gate runs before
# pushing. It runs every step, prints the ones that failed, and exits non-zero
# if any did. A missing tool is a failure that names the tool, never a skip.
#
# Left to CI: macos-test (go test -v on macOS runners, same tests as here when
# run on a Mac), helper and notch-core (Swift), openspec validation, the
# changelog-owner check, and the -v rerun of the sops integration tests (the
# same tests already run, and must pass, in step "test").
#
# Usage: scripts/check.sh            run every step (from anywhere in the repo)
#        scripts/check.sh --no-test  run every step but the tests, the slowest
#                                    one, for a stop check with a time limit;
#                                    rg, sops and age are not needed
#        scripts/check.sh gofmt      run only the gofmt step
set -uo pipefail

# Prints the header comment above: every line from line 2 up to the first
# line that is not a comment, so the range cannot go stale.
usage() {
	awk 'NR == 1 { next } !/^#/ { exit } { sub(/^# ?/, ""); print }' "${BASH_SOURCE[0]}"
}

only=
run_tests=1
case "${1:-}" in
-h | --help | help)
	usage
	exit 0
	;;
gofmt) only=gofmt ;;
--no-test) run_tests=0 ;;
"") ;;
*)
	echo "check.sh: unknown argument: $1" >&2
	usage >&2
	exit 2
	;;
esac

SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd) || exit 2
ROOT=$(cd "$SCRIPT_DIR/.." && pwd) || exit 2
cd "$ROOT" || exit 2

# golangci-lint version CI pins (ci.yml lint job). Built with go run so the
# local binary's Go version cannot drift from the module's (CONTRIBUTING.md).
GOLANGCI_LINT_VERSION=v2.13.1

failed=()

# step NAME CMD... runs one step, records NAME on failure, and keeps going.
step() {
	local name=$1 started=$SECONDS rc
	shift
	echo "==> $name"
	"$@"
	rc=$?
	if [ "$rc" -eq 0 ]; then
		echo "    ok: $name ($((SECONDS - started))s)"
	else
		echo "    FAILED: $name (exit $rc, $((SECONDS - started))s)"
		failed+=("$name")
	fi
}

need_tool() {
	if ! command -v "$1" >/dev/null 2>&1; then
		echo "    missing tool: $1 ($2)"
		failed+=("missing tool: $1")
		return 1
	fi
}

# existing_paths filters a NUL-separated path list down to paths on disk.
# shellcheck disable=SC2329 # called from gofmt_clean, which step calls
existing_paths() {
	local path
	while IFS= read -r -d '' path; do
		if [ -e "$path" ]; then
			printf '%s\0' "$path"
		fi
	done
}

# shellcheck disable=SC2329 # called through step
gofmt_clean() {
	# Tracked and untracked-but-not-ignored Go files, not `gofmt -l .`: that
	# walks into gitignored trees such as .claude/worktrees/, where other
	# branches' checkouts live, and would report their files as this tree's.
	# A tracked file deleted without `git rm` is still in the index, so drop
	# paths not on disk; gofmt would fail on them with "no such file".
	local unformatted
	unformatted=$(git ls-files -z -co --exclude-standard -- '*.go' | existing_paths | xargs -0 gofmt -l) || return 1
	if [ -n "$unformatted" ]; then
		echo "Not gofmt-formatted:"
		echo "$unformatted"
		return 1
	fi
}

# shellcheck disable=SC2329 # called through step
lint() {
	# .golangci.yml reports only findings new since origin/main; without that
	# ref the run would compare against nothing.
	if ! git rev-parse --verify --quiet origin/main >/dev/null; then
		echo "origin/main is missing; run: git fetch origin main"
		return 1
	fi
	local gover
	gover=$(awk '$1 == "go" { print $2; exit }' go.mod)
	if [ -z "$gover" ]; then
		echo "could not read the go line from go.mod"
		return 1
	fi
	# A newer local Go minor than the pinned linter supports gives misleading
	# typecheck errors, so build and run it with go.mod's toolchain.
	# The linter and toolchain are downloaded, so pin checksum verification
	# against sum.golang.org: clear the variables that can turn it off, and set
	# GOENV=off because go falls back to `go env -w` values for empty ones.
	env -u GONOSUMDB -u GOPRIVATE -u GOINSECURE -u GOFLAGS GOENV=off \
		GOSUMDB=sum.golang.org GOTOOLCHAIN="go$gover" go run "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$GOLANGCI_LINT_VERSION" run
}

if [ "$only" = gofmt ]; then
	need_tool git "lists the Go files" || exit 1
	need_tool gofmt "formatting check" || exit 1
	step "gofmt" gofmt_clean
	if [ "${#failed[@]}" -eq 0 ]; then
		exit 0
	fi
	exit 1
fi

echo "==> tools"
tools_ok=1
need_tool git "lint compares against origin/main" || tools_ok=0
need_tool go "build, vet, test, lint" || tools_ok=0
need_tool gofmt "formatting check" || tools_ok=0
if [ "$run_tests" -eq 1 ]; then
	need_tool rg "FORGECTL_REQUIRE_RG tests" || tools_ok=0
	need_tool sops "FORGECTL_REQUIRE_SOPS_INTEGRATION tests" || tools_ok=0
	need_tool age "FORGECTL_REQUIRE_SOPS_INTEGRATION tests" || tools_ok=0
	need_tool age-keygen "FORGECTL_REQUIRE_SOPS_INTEGRATION tests" || tools_ok=0
fi

if command -v go >/dev/null 2>&1; then
	step "build" go build ./...
	step "vet" go vet ./...
	step "vet (GOOS=windows)" env GOOS=windows go vet ./...
	step "vet (GOOS=freebsd)" env GOOS=freebsd go vet ./...
	# The FORGECTL_REQUIRE_* variables turn a tool-absent skip into a failure,
	# as in CI. With a tool missing these tests fail; that failure is wanted.
	if [ "$run_tests" -eq 1 ]; then
		step "test" env FORGECTL_REQUIRE_SOPS_INTEGRATION=1 \
			FORGECTL_REQUIRE_RG=1 go test ./...
	fi
	if command -v gofmt >/dev/null 2>&1; then
		step "gofmt" gofmt_clean
	fi
	if command -v git >/dev/null 2>&1; then
		step "lint (golangci-lint $GOLANGCI_LINT_VERSION)" lint
	fi
fi

echo
if [ "${#failed[@]}" -eq 0 ] && [ "$tools_ok" -eq 1 ]; then
	if [ "$run_tests" -eq 1 ]; then
		echo "check.sh: all checks passed"
	else
		echo "check.sh: all checks passed; tests NOT run (--no-test)"
	fi
	exit 0
fi
echo "check.sh: ${#failed[@]} failed:"
for name in "${failed[@]}"; do
	echo "  - $name"
done
exit 1
