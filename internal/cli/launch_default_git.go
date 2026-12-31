package cli

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cameronsjo/forgectl/internal/gitenv"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// syncOutcome records what the commit+push attempt did, so the caller can tell
// the operator whether the change reached the other machines.
type syncOutcome struct {
	repoRoot  string
	committed bool // the new value is in a local commit, from this run or an earlier one
	pushed    bool
	noChange  bool   // the value was already committed and pushed
	pushCmd   string // the push to run by hand; set when the commit stayed local
	err       error  // why the change did not reach the remote
}

// pushDefaultsSource commits just the one defaults file and pushes it, so a
// `launch default set` reaches the other machines with no further step. It
// stages and commits only that pathspec — never `git add -A`, never another
// path's staged changes — and never force-pushes. A push carries every unpushed
// commit on the branch, so it is held back when one of them changes any other
// file: those are the operator's to send. Unpushed commits that change only the
// defaults file go along, which is how the next set retries a failed push. A
// push that is held back, rejected or fails is reported; the commit is left
// local so nothing is lost. source must be an absolute, ~-expanded path.
// Every git call goes through gitenv so the repo's git-environment pin holds.
func pushDefaultsSource(ctx context.Context, run gitenv.Runner, source string) syncOutcome {
	dir := filepath.Dir(source)
	where, err := gitenv.Run(ctx, run, gitenv.Local, "-C", dir, "rev-parse", "--show-toplevel", "--show-prefix")
	if err != nil {
		return syncOutcome{err: fmt.Errorf("defaults_source %s is not in a git repository: %w", safePath(source), err)}
	}
	// The prefix line is empty, and trimmed away, for a file at the root.
	root, prefix, _ := strings.Cut(where, "\n")
	rel := path.Join(prefix, filepath.Base(source))

	// Stage only the defaults file.
	if _, err := gitenv.Run(ctx, run, gitenv.Local, "-C", root, "add", "--", source); err != nil {
		return syncOutcome{repoRoot: root, err: fmt.Errorf("git add: %w", err)}
	}

	// Commit when there is something to. `git diff --cached --quiet -- <file>` exits 0 when nothing is staged for
	// the file and nonzero when there is a staged change.
	changed := false
	if _, err := gitenv.Run(ctx, run, gitenv.Local, "-C", root, "diff", "--cached", "--quiet", "--", source); err != nil {
		// Commit only this pathspec, leaving any other staged change untouched.
		if _, err := gitenv.Run(ctx, run, gitenv.Local, "-C", root, "commit", "-m", "forgectl: sync launch defaults", "--", source); err != nil {
			return syncOutcome{repoRoot: root, err: fmt.Errorf("git commit: %w", err)}
		}
		changed = true
	}

	oc := syncOutcome{repoRoot: root, committed: true, pushCmd: pushCommand(root)}
	up, err := currentUpstream(ctx, run, root)
	if err != nil {
		oc.err = err
		return oc
	}
	oc.pushCmd = pushCommand(root, up.remote, up.branch+":"+up.ref)

	files, err := unpushedFiles(ctx, run, root, up)
	if err != nil {
		oc.err = fmt.Errorf("could not list the unpushed commits on %s: %w", safeLabel(up.branch), err)
		return oc
	}
	if !changed && !slices.Contains(files, rel) {
		return syncOutcome{repoRoot: root, noChange: true}
	}
	if others := slices.DeleteFunc(files, func(f string) bool { return f == rel }); len(others) > 0 {
		oc.err = fmt.Errorf("%s has unpushed commits that change other files (%s), and a push would send those too",
			safeLabel(up.branch), summarizeFiles(others))
		return oc
	}

	// Push the commit that was just checked, not whatever HEAD is by now, to the
	// branch's own upstream and nowhere else. --no-follow-tags and
	// --no-recurse-submodules override config that would send more. No force,
	// and the ext/fd transports stay refused as elsewhere in the repo.
	if _, err := gitenv.RunRefusing(ctx, run, gitenv.Transport, []string{"ext", "fd"}, "-C", root,
		"push", "--no-follow-tags", "--no-recurse-submodules", up.remote, up.head+":"+up.ref); err != nil {
		oc.err = fmt.Errorf("git push (the branch may have moved, or pushes to it may be restricted): %w", err)
		return oc
	}
	return syncOutcome{repoRoot: root, committed: true, pushed: true}
}

// pushCommand is the push for the operator to run by hand, quoted for a shell.
func pushCommand(root string, args ...string) string {
	return termsafe.QuoteArgv(append([]string{gitenv.Bin, "-C", root, "push"}, args...))
}

// upstream is the checked-out branch and the remote branch it pushes to.
type upstream struct {
	branch   string // local branch name
	head     string // the commit it points at
	remote   string // remote name
	ref      string // full ref on the remote, refs/heads/<name>
	tracking string // the local ref that records the remote's last known position
}

// currentUpstream reads root's checked-out branch and its upstream. It refuses
// a detached HEAD and a branch with no remote upstream: there is no branch to
// push to, and nothing to compare against to tell what is unpushed.
func currentUpstream(ctx context.Context, run gitenv.Runner, root string) (upstream, error) {
	ref, err := gitenv.Run(ctx, run, gitenv.Local, "-C", root, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return upstream{}, errors.New("no branch is checked out there")
	}
	// Tabs cannot appear in a ref or remote name, and an exact refname matches
	// itself and refs below it, which cannot exist beside it.
	out, err := gitenv.Run(ctx, run, gitenv.Local, "-C", root, "for-each-ref",
		"--format=%(objectname)%09%(upstream:remotename)%09%(upstream:remoteref)%09%(upstream)", ref)
	if err != nil {
		return upstream{}, fmt.Errorf("could not read the branch's upstream: %w", err)
	}
	up := upstream{branch: strings.TrimPrefix(ref, "refs/heads/")}
	if f := strings.Split(out, "\t"); len(f) == 4 {
		up.head, up.remote, up.ref, up.tracking = f[0], f[1], f[2], f[3]
	}
	if up.remote == "" || up.remote == "." || up.ref == "" || up.tracking == "" {
		return upstream{}, fmt.Errorf("%s has no upstream branch on a remote", safeLabel(up.branch))
	}
	return up, nil
}

// unpushedFiles lists, sorted, every file changed by a commit the upstream does
// not have, as repository-relative paths. It reads each commit and not the net
// diff, because a push sends a change even when a later commit undoes it. A
// merge contributes only the files it changed against every parent, so merging
// the upstream in does not count as changing the upstream's files. A rename
// counts as both of its paths.
func unpushedFiles(ctx context.Context, run gitenv.Runner, root string, up upstream) ([]string, error) {
	out, err := gitenv.Run(ctx, run, gitenv.Local, "-C", root, "log", "-z", "--format=", "--name-only",
		"--diff-merges=combined", "--no-renames", "--no-relative", "--ignore-submodules=none",
		up.tracking+".."+up.head, "--")
	if err != nil {
		return nil, err
	}
	files := strings.FieldsFunc(out, func(r rune) bool { return r == 0 })
	slices.Sort(files)
	return slices.Compact(files), nil
}

// summarizeFiles names the first few files and counts the rest.
func summarizeFiles(files []string) string {
	const shown = 3
	quoted := make([]string, 0, shown)
	for _, f := range files[:min(shown, len(files))] {
		quoted = append(quoted, safePath(f))
	}
	s := strings.Join(quoted, ", ")
	if n := len(files) - shown; n > 0 {
		s += fmt.Sprintf(" and %d more", n)
	}
	return s
}
