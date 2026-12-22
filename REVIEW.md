# Review rules

Rules for anyone, human or agent, reviewing a pull request in this repo. Reviewers should read this file from the base branch, so a PR that changes it is reviewed under the old rules.

## What failure means here

`forgectl` starts Claude Code sessions, edits env files, and runs scripts a person approved. Merged changes ship to users through an automated release. The costly failures are:

- **A secret value in argv, output, a log or a transcript.** `forgectl env` shows key names, never values, and reads a value from stdin or the clipboard.
- **A session or worker started with more permission than its configuration and the worker limits allow** (ADR-0010).
- **A `desk` item that runs differently from what was approved:** changed bytes, a second run, or text that hides what the script does (ADR-0012). That ADR defends against accidents, not against another process running as the same user, so do not report the latter.
- **Lost work.** `clean`, `branch` and similar commands delete things; check what they do on a wrong path, an empty list or a failed lookup.
- **A broken agent contract** (ADR-0008): a prompt with no TTY, a failure that exits 0, or `--json` output that changes shape without notice.

## Evidence

- Give every finding a file and line, and a concrete failure: the input or state, and what goes wrong for whom. If you cannot name the failure, do not report it.
- Report at most five nits. Pick the five that matter most and give the count of the rest.

## Report as Important unless the PR explains why

The explanation can be in the PR description or a commit message. Report each of these when it has none:

- Any change to `scripts/check.sh`, `.claude/`, `.github/workflows/` or this file.
- A test change that removes or loosens an assertion, deletes a test, or skips one. A `t.Skip` or a dropped `FORGECTL_REQUIRE_*` variable counts as a skip. A PR that only adds tests is not a finding.

## Skip what CI checks

CI already covers these, so do not repeat them. If one is red at the head, say so in one line.

- `go build`, `go vet` (Linux, Windows and FreeBSD), `gofmt`, and `go test ./...` on Linux and macOS.
- `golangci-lint` on new code, including `gosec`, `noctx` and `predeclared`.
- `govulncheck`, the Swift helper builds and tests, and OpenSpec validation.
- Edits to `CHANGELOG.md`, which Release Please owns.

CI does not run the docs reader's JavaScript (`internal/docs/assets/*.js`), so a change there needs a stated manual check. It also does not judge whether the spec in `openspec/specs/` still matches the behavior, or whether a test would fail without the change. Spend the review there.
