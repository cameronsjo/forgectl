package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/cameronsjo/forgectl/internal/exec"
)

// syncOutcome records what the commit+push attempt did, so the caller can tell
// the operator whether the change reached the other machines.
type syncOutcome struct {
	repoRoot  string
	committed bool
	pushed    bool
	noChange  bool
	err       error
}

// pushDefaultsSource commits just the one defaults file and pushes it, so a
// `launch default set` reaches the other machines with no further step. It
// stages and commits only that pathspec — never `git add -A`, never another
// path's staged changes — and never force-pushes. A non-fast-forward (the
// branch moved), a protected branch, or no network is reported; the commit is
// left local so nothing is lost. source must be an absolute, ~-expanded path.
func pushDefaultsSource(ctx context.Context, run exec.Runner, source string) syncOutcome {
	dir := filepath.Dir(source)
	root, err := run.Run(ctx, "git", "-C", dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return syncOutcome{err: fmt.Errorf("defaults_source %s is not in a git repository: %w", source, err)}
	}
	root = strings.TrimSpace(root)

	// Stage only the defaults file.
	if _, err := run.Run(ctx, "git", "-C", root, "add", "--", source); err != nil {
		return syncOutcome{repoRoot: root, err: fmt.Errorf("git add: %w", err)}
	}

	// `git diff --cached --quiet -- <file>` exits 0 when nothing is staged for
	// the file (already in sync) and nonzero when there is a staged change.
	if _, err := run.Run(ctx, "git", "-C", root, "diff", "--cached", "--quiet", "--", source); err == nil {
		return syncOutcome{repoRoot: root, noChange: true}
	}

	// Commit only this pathspec, leaving any other staged change untouched.
	if _, err := run.Run(ctx, "git", "-C", root, "commit", "-m", "forgectl: sync launch defaults", "--", source); err != nil {
		return syncOutcome{repoRoot: root, err: fmt.Errorf("git commit: %w", err)}
	}

	if _, err := run.Run(ctx, "git", "-C", root, "push"); err != nil {
		return syncOutcome{repoRoot: root, committed: true, err: fmt.Errorf("git push (the branch may have moved, or pushes to it may be restricted): %w", err)}
	}
	return syncOutcome{repoRoot: root, committed: true, pushed: true}
}
