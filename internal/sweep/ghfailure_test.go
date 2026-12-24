package sweep

import (
	"context"
	osexec "os/exec"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/ghfail"
)

// TestGhFailureKeepsOnlyTheCause: the category reaches the --json code, and
// gh's own text never reaches the error.
func TestGhFailureKeepsOnlyTheCause(t *testing.T) {
	const secret = "ghp_secret123" //nolint:gosec // G101: a fake token
	down := &exec.CommandError{Name: "gh", ExitCode: 1, Stderr: "error connecting to api.github.com " + secret}
	missing := &exec.CommandError{Name: "gh", ExitCode: -1, Err: osexec.ErrNotFound}
	for err, want := range map[error]ghfail.Cause{down: ghfail.Unreachable, missing: ghfail.Missing} {
		got := ghFailure(t.Context(), err, "gh search prs")
		if ghfail.Classify(got) != want || strings.Contains(got.Error(), secret) {
			t.Errorf("ghFailure = %q, cause %d; want cause %d and no gh text", got, ghfail.Classify(got), want)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := ghfail.Classify(ghFailure(ctx, down, "gh search prs")); got != ghfail.Canceled {
		t.Errorf("canceled: cause = %d, want Canceled", got)
	}
}
