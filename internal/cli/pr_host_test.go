package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/pr"
	"github.com/spf13/cobra"
)

// unseenHost cannot see any recorded review, and says it cannot tell about one
// only when it is handed the identity in its record.
type unseenHost struct{ pr.ReviewHost }

func (unseenHost) List(_ context.Context, known []pr.ReviewKey) ([]pr.HostedReview, error) {
	var rows []pr.HostedReview
	for _, key := range known {
		if key.ID != "" {
			rows = append(rows, pr.HostedReview{ID: key.ID, Name: key.Name, State: pr.StateUnknown})
		}
	}
	return rows, nil
}

func TestPrList_AReviewTheHostCannotSeeIsNotListedAsGone(t *testing.T) {
	dir := t.TempDir()
	ref := pr.Ref{Owner: "o", Repo: "r", Number: 1}
	summaries := seedPhasedSummaries(t, dir, []phasedRecord{{ref: ref, phase: pr.PhaseActive, withWorkspace: true}})
	client := pr.New(&exec.FakeRunner{}, pr.WithSessionsDir(dir), pr.WithReviewHost(unseenHost{}))

	live, state := prListLiveness(context.Background(), client, summaries)
	if got := sessionStatus(live, summaries[0], state); got != "?" {
		t.Errorf("status = %q, want ?", got)
	}
}

// TestPrAmbiguousReview_AnyHostGetsTheNote: the note follows the host's
// verdict, not a tmux error.
func TestPrAmbiguousReview_AnyHostGetsTheNote(t *testing.T) {
	refused := fmt.Errorf("refusing to tear down o/r#1: %w", errors.Join(pr.ErrReviewAmbiguous, errors.New("another host")))
	const want = "so none was killed"

	if line := cleanupFailureLine(pr.CleanupFailure{Path: "/s/o-r-1-1.json", Err: refused}); !strings.Contains(line, want) {
		t.Errorf("cleanup line = %q, want %q", line, want)
	}
	var stderr bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetErr(&stderr)
	noteTeardownRefusal(cmd, refused, "/s/o-r-1-1.json")
	if !strings.Contains(stderr.String(), want) {
		t.Errorf("teardown stderr = %q, want %q", stderr.String(), want)
	}
}
