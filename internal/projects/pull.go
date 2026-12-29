package projects

import (
	"context"
	"strings"
	"sync"

	"github.com/cameronsjo/forgectl/internal/gitenv"
)

// PullStatus classifies the outcome of pulling one project.
type PullStatus int

const (
	// PullUpToDate means the pull ran and the repo was already current.
	PullUpToDate PullStatus = iota
	// PullUpdated means the pull ran and brought in new commits.
	PullUpdated
	// PullSkippedDirty means the pull did not run because the working tree
	// had modified or untracked files.
	PullSkippedDirty
	// PullSkippedUnknown means the pull did not run because the repo's git
	// status check itself failed, so its working-tree state was never read.
	PullSkippedUnknown
	// PullFailed means the pull ran and git returned an error.
	PullFailed
)

// String renders a PullStatus for logging and test failure messages.
func (s PullStatus) String() string {
	switch s {
	case PullUpToDate:
		return "up-to-date"
	case PullUpdated:
		return "updated"
	case PullSkippedDirty:
		return "skipped-dirty"
	case PullSkippedUnknown:
		return "skipped-unknown"
	case PullFailed:
		return "failed"
	default:
		return "unknown"
	}
}

// PullResult is the outcome of pulling one discovered project.
type PullResult struct {
	Name   string
	Dir    string
	Status PullStatus
	Err    error
}

// pullConcurrency caps concurrent `git pull --rebase` network invocations in
// PullAll while preserving deterministic discovery order.
const pullConcurrency = 6

// PullAll walks dir (c.Dir when dir is empty) the same way Discover does, then
// runs `git pull --rebase` across every discovered repo with bounded
// concurrency, returning outcomes in deterministic discovery order. A repo with
// a dirty working tree (modified or untracked files) is skipped rather than
// pulled — Ahead alone doesn't count as dirty since a rebase pull handles
// unpushed local commits fine. A repo whose git status check itself failed
// (StatusUnknown) is also skipped — its working-tree state was never read, so
// pulling into it would run blind.
func (c *Client) PullAll(ctx context.Context, dir string) ([]PullResult, error) {
	if dir == "" {
		dir = c.Dir
	}
	projs, err := c.discoverDir(ctx, dir)
	if err != nil {
		return nil, err
	}
	targets := make([]Project, 0, len(projs))
	for _, p := range projs {
		// discoverDir includes plain non-git directories too (list/pick display
		// them, and a non-git dir carries the same zero GitStatus as a clean
		// repo). They are not repos to pull, so skip them — shelling `git pull`
		// into a non-repo errors and would misreport as PullFailed.
		if isGitRepo(p.Dir) {
			targets = append(targets, p)
		}
	}
	results := make([]PullResult, len(targets))
	sem := make(chan struct{}, pullConcurrency)
	var wg sync.WaitGroup
	for i, p := range targets {
		switch {
		case p.Status.State == StatusUnknown:
			results[i] = PullResult{Name: p.Name, Dir: p.Dir, Status: PullSkippedUnknown}
		case p.Status.Modified > 0 || p.Status.Untracked > 0:
			results[i] = PullResult{Name: p.Name, Dir: p.Dir, Status: PullSkippedDirty}
		default:
			sem <- struct{}{}
			wg.Go(func() {
				defer func() { <-sem }()
				// The checkout's own config may name an ext:: or fd:: remote and
				// allow it with protocol.<name>.allow=always, which then runs the
				// remote's command (measured on git 2.43). RunBinRefusing's -c
				// outranks that, and its GIT_ALLOW_PROTOCOL filter outranks an
				// inherited list that names them (#987).
				out, pullErr := gitenv.RunBinRefusing(ctx, c.run, c.gitBinary(), gitenv.Transport, []string{"ext", "fd"}, "-C", p.Dir, "pull", "--rebase")
				results[i] = PullResult{Name: p.Name, Dir: p.Dir, Status: classifyPull(out, pullErr), Err: pullErr}
			})
		}
	}
	wg.Wait()
	return results, nil
}

// classifyPull maps a `git pull --rebase` invocation's output/error to a
// PullStatus. Deliberately doesn't pass --quiet to the pull itself — that
// flag suppresses the "up to date" string this depends on.
func classifyPull(out string, err error) PullStatus {
	if err != nil {
		return PullFailed
	}
	if out == "" || strings.Contains(strings.ToLower(out), "up to date") {
		return PullUpToDate
	}
	return PullUpdated
}
