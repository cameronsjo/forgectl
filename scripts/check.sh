#!/usr/bin/env bash
# Fast local subset of CI (.github/workflows/ci.yml): the build-test job's
# commands plus the lint job's golangci-lint run. CI stays the authority with
# its pinned tools; this script is what a session or a Stop gate runs before
# pushing. It runs every step, prints the ones that failed, and exits non-zero
# if any did. A missing tool is a failure that names the tool, never a skip.
#
# Left to CI: macos-test (go test -v on macOS runners, same tests as here when
# run on a Mac), tmux-escaped-rendering (needs tmux 3.4 in a container), helper
# and notch-core (Swift), openspec validation, the changelog-owner check, and
# the -v reruns of the sops and tmux integration tests (the same tests already
# run, and must pass, in step "test").
#
# Usage: scripts/check.sh        (from anywhere inside the repo)
set -uo pipefail

usage() {
	sed -n '2,13p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
}

case "${1:-}" in
-h | --help | help)
	usage
	exit 0
	;;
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

# shellcheck disable=SC2329 # called through step
gofmt_clean() {
	# Tracked and untracked-but-not-ignored Go files, not `gofmt -l .`: that
	# walks into gitignored trees such as .claude/worktrees/, where other
	# branches' checkouts live, and would report their files as this tree's.
	local unformatted
	unformatted=$(git ls-files -z -co --exclude-standard -- '*.go' | xargs -0 gofmt -l) || return 1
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
	GOTOOLCHAIN="go$gover" go run "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$GOLANGCI_LINT_VERSION" run
}

echo "==> tools"
tools_ok=1
need_tool git "lint compares against origin/main" || tools_ok=0
need_tool go "build, vet, test, lint" || tools_ok=0
need_tool gofmt "formatting check" || tools_ok=0
need_tool tmux "FORGECTL_REQUIRE_TMUX tests" || tools_ok=0
need_tool rg "FORGECTL_REQUIRE_RG tests" || tools_ok=0
need_tool sops "FORGECTL_REQUIRE_SOPS_INTEGRATION tests" || tools_ok=0
need_tool age "FORGECTL_REQUIRE_SOPS_INTEGRATION tests" || tools_ok=0
need_tool age-keygen "FORGECTL_REQUIRE_SOPS_INTEGRATION tests" || tools_ok=0

if command -v go >/dev/null 2>&1; then
	step "build" go build ./...
	step "vet" go vet ./...
	step "vet (GOOS=windows)" env GOOS=windows go vet ./...
	step "vet (GOOS=freebsd)" env GOOS=freebsd go vet ./...
	# The FORGECTL_REQUIRE_* variables turn a tool-absent skip into a failure,
	# as in CI. With a tool missing these tests fail; that failure is wanted.
	step "test" env FORGECTL_REQUIRE_TMUX=1 FORGECTL_REQUIRE_SOPS_INTEGRATION=1 \
		FORGECTL_REQUIRE_RG=1 go test ./...
	if command -v gofmt >/dev/null 2>&1; then
		step "gofmt" gofmt_clean
	fi
	if command -v git >/dev/null 2>&1; then
		step "lint (golangci-lint $GOLANGCI_LINT_VERSION)" lint
	fi
fi

echo
if [ "${#failed[@]}" -eq 0 ] && [ "$tools_ok" -eq 1 ]; then
	echo "check.sh: all checks passed"
	exit 0
fi
echo "check.sh: ${#failed[@]} failed:"
for name in "${failed[@]}"; do
	echo "  - $name"
done
exit 1
