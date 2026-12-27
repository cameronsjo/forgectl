// Package branch is the ops layer for `forgectl branch`: enumerate local and
// remote-tracking git branches, classify each against SERVER-SIDE PR truth,
// and prune the ones that are actually safe to delete. It knows nothing of
// Cobra — that decoupling is the house pattern (see internal/net,
// internal/docker).
//
// forgectl branch ships FLAT — no `forgectl git` parent command. If future
// git verbs (tag prune, stash sweep, …) show up, that's the moment to
// reconsider a parent group; one verb doesn't justify it yet.
//
// This package exists specifically to encode five subtle git/gh gotchas as
// enforced behavior, not just documentation. branch_test.go asserts each one
// against exec.FakeRunner.Calls:
//
//  1. `git branch --merged <default>` misses squash-merged branches — a
//     squash-merged commit is never a literal ancestor of the default branch.
//     Merged-ness is decided by the PR's server-side state (`gh pr list
//     --state merged`), never local ancestry alone. Info.MergedLocally is
//     reported for visibility but Classify never reads it.
//  2. A branch an OPEN PR is based on must never be deleted underneath it —
//     Prune refuses anything Classify didn't mark SafeToDelete, and Classify
//     marks any branch that is an open PR's head or base Blocked before it
//     even looks at merge state.
//  3. `git worktree remove` MUST run (and succeed) BEFORE `git branch
//     -d`/`-D` for a worktree-attached branch — deleteLocal enforces that
//     order unconditionally; attempting the reverse fails git itself
//     ("used by worktree at …"), but getting the ORDER right belongs to the
//     tool, not the operator.
//  4. Remote-deletion verification uses the SINGULAR
//     repos/{owner}/{repo}/git/ref/heads/{branch} endpoint. The PLURAL
//     repos/{owner}/{repo}/git/refs/heads/{branch} form is a prefix-match LIST
//     endpoint that returns 200 with an empty array for a branch that no
//     longer exists — trusting it would silently report a failed delete as a
//     success.
//  5. A local `git branch -D` (force, not `-d`) runs ONLY once
//     Info.MergedOnServer is true (rule 1's server truth) — `-D` is
//     deliberate, not a shortcut: git's own `-d` ancestry check would refuse a
//     squash-merged branch for the exact reason `--merged` misses it.
package branch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/gitenv"
	"github.com/cameronsjo/forgectl/internal/pr"
	"github.com/cameronsjo/forgectl/internal/sandbox"
	"github.com/cameronsjo/forgectl/internal/surface/worker"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// defaultRemoteName is New's built-in remote, overridable via Option and
// per-call via EnumerateOptions/PruneOptions. fallbackDefaultBranch is the
// protected branch Enumerate assumes only when no default branch was given
// and detectDefaultBranch could not read one (#1686).
const (
	defaultRemoteName     = "origin"
	fallbackDefaultBranch = "main"
)

// ghListLimit bounds every `gh pr list` query so a very active repo doesn't
// silently truncate at gh's default of 30.
const ghListLimit = "500"

// branchEchoMaxRunes caps a branch or remote name quoted in an error (#934),
// in input runes (termsafe.QuoteTextMax). 256 holds git's longest practical
// ref name whole; a longer one ends in an ellipsis outside the quote.
const branchEchoMaxRunes = 256

// Client enumerates and prunes git branches. Every git/gh shell-out goes
// through the exec.Runner seam, never os/exec directly.
type Client struct {
	run exec.Runner

	remoteName    string
	defaultBranch string
}

// Option configures a Client at construction.
type Option func(*Client)

// WithRemoteName overrides the default remote New assumes ("origin") when a
// call doesn't specify its own.
func WithRemoteName(name string) Option {
	return func(c *Client) { c.remoteName = name }
}

// WithDefaultBranch pins the default (protected) branch when a call doesn't
// specify its own. Without it, Enumerate detects the repository's default
// branch (detectDefaultBranch).
func WithDefaultBranch(name string) Option {
	return func(c *Client) { c.defaultBranch = name }
}

// New builds a Client over the given Runner.
func New(run exec.Runner, opts ...Option) *Client {
	c := &Client{
		run:        run,
		remoteName: defaultRemoteName,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// EnumerateOptions configures Enumerate.
type EnumerateOptions struct {
	// Local includes branches from refs/heads.
	Local bool
	// Remote includes branches from refs/remotes/<RemoteName>.
	Remote bool
	// RemoteName overrides the Client's configured remote for this call.
	RemoteName string
	// DefaultBranch overrides the Client's configured default (protected)
	// branch for this call. When neither names one, Enumerate detects it.
	DefaultBranch string
	// IncludeGone additionally surfaces upstream-gone branches that have no
	// server-confirmed merge (NeedsAttention). Without it, a branch that is
	// merely "gone" with no PR evidence either way is omitted from the report
	// entirely rather than adding noise for every stale feature branch.
	IncludeGone bool
}

// Enumerate gathers local/remote branches, worktree attachments, and
// open/merged PR state from git and gh, classifies every branch, and returns
// the grouped Report — `forgectl branch`'s dry-run output.
func (c *Client) Enumerate(ctx context.Context, opts EnumerateOptions) (Report, error) {
	remoteName := firstNonEmpty(opts.RemoteName, c.remoteName)
	defaultBranch := firstNonEmpty(opts.DefaultBranch, c.defaultBranch)
	if err := sandbox.RejectOptionLike("remote", remoteName); err != nil {
		return Report{}, err
	}
	if defaultBranch == "" {
		defaultBranch = c.detectDefaultBranch(ctx, remoteName)
	}
	if err := sandbox.RejectOptionLike("default-branch", defaultBranch); err != nil {
		return Report{}, err
	}

	slog.Debug("Preparing to enumerate branches.", "local", opts.Local, "remote", opts.Remote, "remoteName", remoteName, "defaultBranch", defaultBranch, "includeGone", opts.IncludeGone)

	worktreeByBranch, err := c.worktrees(ctx)
	if err != nil {
		return Report{}, err
	}
	currentTop := c.currentWorktree(ctx)

	var (
		openRows   []ghPRRow
		openErr    error
		mergedRows []ghPRRow
		mergedErr  error
		prWG       sync.WaitGroup
	)
	prWG.Go(func() { openRows, openErr = c.prHeadsByState(ctx, "open") })
	prWG.Go(func() { mergedRows, mergedErr = c.prHeadsByState(ctx, "merged") })
	prWG.Wait()

	openPRsUnknown := openErr != nil
	if openErr != nil {
		slog.Warn("Failed to list open PRs; open-PR blocking may be incomplete, and pruning is refused.", "error", openErr)
		openRows = nil
	}
	openByHead := make(map[string]int, len(openRows))
	// An open PR's base branch must stay too: deleting it closes the PR,
	// which is how a stack's upper PR dies once the lower one merges (#1689).
	openByBase := make(map[string]int, len(openRows))
	for _, r := range openRows {
		openByHead[r.HeadRefName] = r.Number
		if r.BaseRefName != "" {
			openByBase[r.BaseRefName] = r.Number
		}
	}
	if mergedErr != nil {
		slog.Warn("Failed to list merged PRs; server-confirmed-merge detection may be incomplete.", "error", mergedErr)
		mergedRows = nil
	}
	// A head name says nothing on its own: a fork PR can share it, and a
	// reused branch keeps it. mergedOnServer checks the head commits
	// against the branch's tips instead. Several merged PRs can share a
	// head name, so keep every head commit.
	mergedHeads := make(map[string][]string)
	for _, r := range mergedRows {
		if r.HeadRefOid == "" {
			continue
		}
		mergedHeads[r.HeadRefName] = append(mergedHeads[r.HeadRefName], r.HeadRefOid)
	}

	infos := make(map[string]*Info)
	// tips holds each branch's local and remote tip commits, whichever
	// sides exist; mergedOnServer checks every one of them.
	tips := make(map[string][]string)

	if opts.Local {
		rows, err := c.localBranches(ctx)
		if err != nil {
			return Report{}, err
		}
		for _, row := range rows {
			infos[row.name] = &Info{
				Name:         row.name,
				LocalExists:  true,
				UpstreamGone: strings.Contains(row.track, "[gone]"),
			}
			tips[row.name] = append(tips[row.name], row.tip)
		}
	}

	if opts.Remote {
		rows, err := c.remoteBranches(ctx, remoteName)
		if err != nil {
			return Report{}, err
		}
		for _, row := range rows {
			info, ok := infos[row.name]
			if !ok {
				info = &Info{Name: row.name}
				infos[row.name] = info
			}
			info.RemoteExists = true
			info.RemoteTip = row.tip
			tips[row.name] = append(tips[row.name], row.tip)
		}
	}

	// git branch --merged <default>: the LOCAL-only signal (see gotcha #1).
	// Reported on Info for visibility; Classify never reads it as a delete
	// signal.
	mergedLocally, err := c.mergedLocally(ctx, defaultBranch)
	if err != nil {
		slog.Warn("Failed to compute git branch --merged; MergedLocally will read false for every branch.", "error", err)
		mergedLocally = nil
	}

	names := make([]string, 0, len(infos))
	for name := range infos {
		names = append(names, name)
	}
	sort.Strings(names)

	toClassify := make([]Info, 0, len(names))
	for _, name := range names {
		info := infos[name]
		info.Protected = name == defaultBranch
		info.MergedLocally = mergedLocally[name]
		info.MergedOnServer = c.mergedOnServer(ctx, name, tips[name], mergedHeads[name])
		info.OpenPRNumber = openByHead[name]
		info.OpenPRBaseNumber = openByBase[name]
		info.WorktreePath = worktreeByBranch[name]
		info.CurrentWorktree = info.WorktreePath != "" && sameDir(info.WorktreePath, currentTop)
		if info.WorktreePath != "" && info.MergedOnServer && info.OpenPRNumber == 0 && info.OpenPRBaseNumber == 0 && !info.CurrentWorktree && !info.Protected {
			// Only a branch that would otherwise be safe to delete pays for
			// the status: nothing else reaches the remove.
			info.WorktreeKeeps = c.worktreeKeeps(ctx, info.WorktreePath)
		}

		if info.UpstreamGone && !info.MergedOnServer && !opts.IncludeGone {
			slog.Debug("Skipping gone-but-unconfirmed branch (pass --include-gone to surface it).", "branch", name)
			continue
		}
		toClassify = append(toClassify, *info)
	}

	report := ClassifyAll(toClassify)
	report.OpenPRsUnknown = openPRsUnknown
	slog.Info("Successfully enumerated branches.", "total", len(toClassify), "safeToDelete", len(report.SafeToDelete), "blocked", len(report.Blocked), "needsAttention", len(report.NeedsAttention))
	return report, nil
}

// PruneOptions configures Prune.
type PruneOptions struct {
	// RemoteName overrides the Client's configured remote for this call.
	RemoteName string
	// Local deletes the local branch (git branch -D) when Info.LocalExists.
	Local bool
	// Remote deletes the remote-tracking branch (git push --delete) when
	// Info.RemoteExists, then verifies the deletion server-side.
	Remote bool
}

// PruneResult is one branch's outcome from Prune.
type PruneResult struct {
	Name    string
	Deleted bool
	Skipped bool
	Reason  string
	Err     error
}

// Prune deletes every item Classify marked SafeToDelete, per opts. Anything
// NOT SafeToDelete is refused and recorded as Skipped — this is a second,
// defense-in-depth gate on top of the caller only passing report.SafeToDelete
// (gotcha #2): even if a caller mistakenly hands Prune a Blocked or
// NeedsAttention item, it never reaches git/gh argv.
func (c *Client) Prune(ctx context.Context, items []Classification, opts PruneOptions) []PruneResult {
	remoteName := firstNonEmpty(opts.RemoteName, c.remoteName)
	resolveOrigin := sync.OnceValues(func() (originRepo, error) {
		return c.resolveRemote(ctx, remoteName)
	})

	results := make([]PruneResult, 0, len(items))
	for _, item := range items {
		if item.Group != SafeToDelete {
			slog.Warn("Refusing to prune a non-safe-to-delete branch.", "branch", item.Info.Name, "group", item.Group, "reason", item.Reason)
			results = append(results, PruneResult{Name: item.Info.Name, Skipped: true, Reason: item.Reason})
			continue
		}

		if err := sandbox.RejectOptionLike("branch", item.Info.Name); err != nil {
			results = append(results, PruneResult{Name: item.Info.Name, Err: err})
			continue
		}

		result := PruneResult{Name: item.Info.Name}
		if opts.Local && item.Info.LocalExists {
			if err := c.deleteLocal(ctx, item.Info); err != nil {
				result.Err = err
				results = append(results, result)
				continue
			}
		}
		if opts.Remote && item.Info.RemoteExists {
			if err := c.deleteRemote(ctx, remoteName, item.Info, resolveOrigin); err != nil {
				result.Err = err
				results = append(results, result)
				continue
			}
		}
		result.Deleted = true
		results = append(results, result)
	}
	return results
}

// deleteLocal removes info's worktree (if attached) BEFORE deleting the local
// branch — gotcha #3. `git branch -d` would refuse a worktree-attached branch
// ("used by worktree at …") regardless, but getting the two calls in the
// right ORDER, unconditionally, is this function's entire job.
func (c *Client) deleteLocal(ctx context.Context, info Info) error {
	if info.WorktreePath != "" {
		// Checked again here, not only at Enumerate: the confirm prompt can
		// sit open while files land in the worktree (#1685).
		if keeps := c.worktreeKeeps(ctx, info.WorktreePath); keeps != "" {
			slog.Error("Failed to remove worktree: it holds files the remove would delete.", "branch", info.Name, "worktree", info.WorktreePath, "reason", keeps)
			return fmt.Errorf("keep worktree %s of branch %s: %s", termsafe.QuotePath(info.WorktreePath), termsafe.QuoteTextMax(info.Name, branchEchoMaxRunes), keeps)
		}
		slog.Debug("Preparing to remove worktree before deleting branch.", "branch", info.Name, "worktree", info.WorktreePath)
		// Unfiltered (#977): worktree remove's dirty check runs status in the
		// worktree, which re-hashes a stat-dirty file through the filter
		// driver its config names, the worktree's own config.worktree
		// included. A listing failure refuses the remove, and the branch
		// stays.
		//
		// The remove's own check obeys status.showUntrackedFiles, and no
		// would let it delete untracked files; it is pinned to all, as
		// surface close pins it (internal/surface/worker/removal.go).
		if _, err := gitenv.RunUnfilteredAlso(ctx, c.run, gitenv.Bin, "", []string{info.WorktreePath}, "-c", "status.showUntrackedFiles=all", "worktree", "remove", "--", info.WorktreePath); err != nil {
			slog.Error("Failed to remove worktree.", "branch", info.Name, "worktree", info.WorktreePath, "error", err)
			// Categorical cause (#717): git's stderr is not echoed; the path
			// and name are quoted so a control or bidi rune stays inert.
			return fmt.Errorf("remove worktree %s before deleting branch %s: %w", termsafe.QuotePath(info.WorktreePath), termsafe.QuoteTextMax(info.Name, branchEchoMaxRunes), termsafe.Categorical("git worktree remove failed", err))
		}
		slog.Debug("Successfully removed worktree.", "branch", info.Name, "worktree", info.WorktreePath)
	}

	// -D (force), not -d: this Info only reaches deleteLocal via Prune's
	// SafeToDelete gate, i.e. info.MergedOnServer is already true (gotcha
	// #1/#5). git's own `-d` runs a LOCAL ancestry check identical in spirit
	// to `--merged` and would refuse a squash-merged branch for the exact
	// reason gotcha #1 exists — using `-D` here is deliberate, not a shortcut
	// around a safety check we've already performed correctly, server-side.
	slog.Debug("Preparing to delete local branch.", "branch", info.Name)
	if _, err := gitenv.Run(ctx, c.run, gitenv.Local, "branch", "-D", "--", info.Name); err != nil {
		slog.Error("Failed to delete local branch.", "branch", info.Name, "error", err)
		return fmt.Errorf("delete local branch %s: %w", termsafe.QuoteTextMax(info.Name, branchEchoMaxRunes), termsafe.Categorical("git branch -D failed", err))
	}
	slog.Info("Successfully deleted local branch.", "branch", info.Name)
	return nil
}

// worktreeKeeps says why the worktree at path must be kept, or "" when
// removing it loses nothing git status would show. git worktree remove
// deletes ignored files without asking, obeys status.showUntrackedFiles
// (no lets it delete untracked files), and never looks at an edit to a
// skip-worktree or assume-unchanged file (#1685). This mirrors surface
// close's checks (internal/surface/worker/removal.go). A check that fails
// keeps the worktree.
//
// status runs unfiltered, as the remove does (#977): it re-hashes a
// stat-dirty file through any filter driver the worktree's config names.
// --no-optional-locks keeps it from rewriting the index on a dry run.
func (c *Client) worktreeKeeps(ctx context.Context, path string) string {
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		// Nothing on disk to lose; the remove only prunes git's record.
		return ""
	}
	status, err := gitenv.RunUnfiltered(ctx, c.run, gitenv.Bin, path, "-c", "status.showUntrackedFiles=all", "--no-optional-locks", "status", "--porcelain", "--ignored", "--untracked-files=all", "--ignore-submodules=dirty")
	if err != nil {
		slog.Warn("Failed to read worktree status; keeping the worktree.", "worktree", path, "error", err)
		return "its status could not be read, so uncommitted, untracked, or ignored files cannot be ruled out"
	}
	if strings.TrimSpace(status) != "" {
		return "it has uncommitted, untracked, or ignored files (git status --porcelain --ignored is not empty), which removing the worktree would delete"
	}
	hidden, err := worker.HiddenEdits(ctx, path, func(args ...string) (string, error) {
		return gitenv.Run(ctx, c.run, gitenv.Local, append([]string{"-C", path}, args...)...)
	})
	if err != nil {
		slog.Warn("Failed to check for hidden edits; keeping the worktree.", "worktree", path, "error", err)
		return "its skip-worktree and assume-unchanged files could not be checked"
	}
	if len(hidden) > 0 {
		return fmt.Sprintf("it has %d edited file(s) marked skip-worktree or assume-unchanged, which git status does not show and removing the worktree would delete", len(hidden))
	}
	return ""
}

// deleteRemote deletes the remote-tracking branch and verifies the deletion
// server-side via the SINGULAR ref endpoint — gotcha #4.
func (c *Client) deleteRemote(ctx context.Context, remoteName string, info Info, resolveOrigin func() (originRepo, error)) error {
	slog.Debug("Preparing to delete remote branch.", "remote", remoteName, "branch", info.Name)
	// The repository's config may name an ext:: or fd:: remote and allow
	// it; refuse both, as every Transport call that reaches a remote does
	// (#987).
	//
	// The merge was confirmed against info.RemoteTip, which is this
	// machine's remote-tracking ref and can be stale. The lease makes the
	// server refuse the delete if the branch has moved since, so commits
	// pushed from elsewhere are never deleted unseen.
	// Without a checked tip there is nothing to lease, so the delete is
	// refused rather than run unconditionally.
	if !isObjectID(info.RemoteTip) {
		return fmt.Errorf("delete remote branch %s: no checked remote tip to lease the delete on", termsafe.QuoteTextMax(info.Name, branchEchoMaxRunes))
	}
	lease := "--force-with-lease=refs/heads/" + info.Name + ":" + info.RemoteTip
	if _, err := gitenv.RunRefusing(ctx, c.run, gitenv.Transport, []string{"ext", "fd"}, "push", lease, remoteName, "--delete", "--", info.Name); err != nil {
		slog.Error("Failed to delete remote branch.", "remote", remoteName, "branch", info.Name, "error", err)
		// Categorical cause (#658): git relays the remote's sideband
		// ("remote: …") on stderr, which is server-chosen text.
		return fmt.Errorf("delete remote branch %s on remote %s: %w", termsafe.QuoteTextMax(info.Name, branchEchoMaxRunes), termsafe.QuoteTextMax(remoteName, branchEchoMaxRunes), termsafe.Categorical("git push --delete failed", err))
	}

	origin, err := resolveOrigin()
	if err != nil {
		return fmt.Errorf("resolve owner/repo to verify remote delete of %s: %w", termsafe.QuoteTextMax(info.Name, branchEchoMaxRunes), err)
	}
	if err := c.verifyRemoteDeleted(ctx, origin, info.Name); err != nil {
		slog.Error("Failed to verify remote branch deletion.", "remote", remoteName, "branch", info.Name, "error", err)
		return err
	}
	slog.Info("Successfully deleted and verified remote branch.", "remote", remoteName, "branch", info.Name)
	return nil
}

// originRepo is the repository a git remote points at: which GitHub host it
// lives on, and its owner/name there.
type originRepo struct {
	host, owner, repo string
}

// resolveRemote reads the PUSH URL of the remote the branch was just deleted
// from (`git remote get-url --push --all <remoteName>`) and takes host,
// owner, and repo from it with pr.ParseRemoteURL. The verification must ask about the
// repository the delete went to: gh's own repo resolution picks a base repo
// (an upstream, a set default) that need not be that remote, and its host
// need not be the remote's either (#413). Within the remote it is the push
// URL, not the fetch URL, because `git push --delete` goes there: a remote
// that fetches from upstream and pushes to a fork (remote.<name>.pushurl)
// would otherwise have its delete verified against upstream, whose 404 for a
// branch it never had reads as success (#707).
//
// A remote can carry several push URLs, and `git push --delete` pushes to
// every one. Without --all, get-url prints only the FIRST and exits 0, which
// would leave the rest unverified. So resolveRemote reads them all and
// refuses more than one as "cannot verify": it does not verify each. That
// fails closed and keeps one repository per verification. A multi-target
// push remote is rare, and the operator can check it by hand.
//
// The URL is hostile input and can carry a credential: the host must pass
// the hostname predicate, owner and repo the owner/repo guard, and every
// error is categorical — the URL is never rendered (#562). An https URL with
// a port is refused, so verification reports "cannot verify" rather than
// guessing a host.
func (c *Client) resolveRemote(ctx context.Context, remoteName string) (originRepo, error) {
	if remoteName == "" || strings.HasPrefix(remoteName, "-") {
		return originRepo{}, errors.New("remote name is not usable as a git argument")
	}
	out, err := gitenv.Run(ctx, c.run, gitenv.Local, "remote", "get-url", "--push", "--all", remoteName)
	if err != nil {
		return originRepo{}, errors.New("could not read the remote's URL")
	}
	if nonEmptyLines(out) > 1 {
		return originRepo{}, errors.New("remote has more than one push URL; cannot verify the delete against a single repository")
	}
	host, owner, repo, ok := pr.ParseRemoteURL(out)
	if !ok {
		return originRepo{}, errors.New("remote URL is not a recognised GitHub repository URL (https without a port, ssh, or scp-style)")
	}
	if !pr.ValidOwnerRepoPart(owner) || !pr.ValidOwnerRepoPart(repo) {
		return originRepo{}, errors.New("remote URL owner/repo is outside the allowed charset")
	}
	return originRepo{host: host, owner: owner, repo: repo}, nil
}

// verifyRemoteDeleted confirms a remote branch is actually gone by querying
// the SINGULAR repos/{owner}/{repo}/git/ref/heads/{branch} endpoint — gotcha
// #4. That endpoint 404s cleanly once the ref is gone. The PLURAL
// repos/{owner}/{repo}/git/refs/heads/{branch} form is deliberately never
// used here: it is a prefix-match LIST endpoint that returns 200 with an
// empty JSON array for a branch that no longer exists, which would mask a
// failed delete as a success.
//
// The query names the remote's host with --hostname. `gh api` does not infer
// a host from the checkout — it asks GH_HOST, else gh's default host — so in
// a GitHub Enterprise checkout an unpinned call asked github.com, got a 404
// for a repository that does not exist there, and reported a delete it never
// verified (#413). The single `--hostname=<host>` token cannot be read as a
// separate flag whatever the host spells, and resolveRemote has already
// validated it.
//
// The query passes -i so gh prints the response's status line first on
// stdout, and isGhNotFound reads the verdict from that line (#812).
//
// The branch name reaches the path escaped, one `/` segment at a time
// (escapeRefPath, #828): gh concatenates the path onto its API prefix, so a
// raw `#` would cut the ref short, a `%XX` would be decoded, and a literal
// `{branch}` would be filled by gh's placeholder expansion. Each of those asks
// about a different ref, whose 404 would read as a confirmed delete of this
// one. (`?` would cut it too, but git refuses `?` in a branch name.)
func (c *Client) verifyRemoteDeleted(ctx context.Context, origin originRepo, name string) error {
	path := fmt.Sprintf("repos/%s/%s/git/ref/heads/%s", origin.owner, origin.repo, escapeRefPath(name))
	_, err := c.run.Run(ctx, "gh", "api", "-i", "--hostname="+origin.host, path)
	if err == nil {
		// The response body is gh output and is not echoed (#562). The name
		// is rendered once, quoted; owner and repo are validated parts.
		return fmt.Errorf("remote branch %s still exists on %s/%s after delete (its ref GET succeeded)", termsafe.QuoteTextMax(name, branchEchoMaxRunes), origin.owner, origin.repo)
	}
	if !isGhNotFound(err) {
		// Categorical cause (#658), as the git push leg: err is gh's stderr,
		// text the host chooses.
		slog.Error("Failed to verify remote branch deletion.", "branch", name, "error", err)
		return fmt.Errorf("verify remote branch %s deletion: %w", termsafe.QuoteTextMax(name, branchEchoMaxRunes), termsafe.Categorical("gh api failed", err))
	}
	return nil
}

// escapeRefPath path-escapes each `/`-separated segment of a ref name and
// rejoins them with `/`, so the name's hierarchy stays the endpoint's path
// and nothing else in it can be read as URL syntax (#828). A `+` is sent as
// %2B, which url.PathEscape leaves literal: `a+b` is a legal branch name, and
// a server that reads `+` in a path as a space would ask about another ref
// (#832).
func escapeRefPath(name string) string {
	segments := strings.Split(name, "/")
	for i, seg := range segments {
		segments[i] = strings.ReplaceAll(url.PathEscape(seg), "+", "%2B")
	}
	return strings.Join(segments, "/")
}

// isGhNotFound reports whether a failed `gh api -i` call got an HTTP 404. It
// reads only the first line of the failed command's stdout, which `-i` makes
// the response's status line: gh prints resp.Proto and resp.Status there
// before anything else, for an error status too, and then exits 1
// (cli/cli pkg/cmd/api/api.go, processResponse). That line is
// "<proto> <code> <reason>", and the code token is authentic: Go's HTTP/1.x
// client parses StatusCode from exactly those three digits, and its HTTP/2
// client builds Status from the parsed code. The reason phrase can be server
// text, so only the code is compared, as a whole token.
//
// It no longer reads stderr (#812). gh's "gh: <message> (HTTP <code>)" line
// is built from the response body, and a body can forge it outright: an
// "errors" string, or an errors array whose message is "Not Found
// (HTTP 404)", prints a 404-shaped line on a 502 or a 403. Every other
// shape fails safe as "verify failed", never as deleted: no stdout (gh never
// reached a response, or the output ceiling dropped it), a first line that is
// not a status line, or any code but 404. So does a status line that the
// Runner's argv scrub rewrote, since the code token is then no longer "404".
// An error that is not a *exec.CommandError is not a 404.
func isGhNotFound(err error) bool {
	var cmdErr *exec.CommandError
	if !errors.As(err, &cmdErr) {
		return false
	}
	line, _, _ := strings.Cut(cmdErr.Output, "\n")
	if !strings.HasPrefix(line, "HTTP/") {
		return false
	}
	fields := strings.Fields(line)
	return len(fields) >= 2 && fields[1] == "404"
}

// localRow is one parsed `git for-each-ref refs/heads` row.
type localRow struct {
	name     string
	upstream string
	track    string
	tip      string
}

// localBranches lists every local branch and its upstream tracking state.
func (c *Client) localBranches(ctx context.Context) ([]localRow, error) {
	out, err := gitenv.Run(ctx, c.run, gitenv.Local, "for-each-ref",
		"--format=%(refname:short)\t%(upstream:short)\t%(upstream:track)\t%(objectname)",
		"--", "refs/heads")
	if err != nil {
		return nil, fmt.Errorf("list local branches: %w", err)
	}
	var rows []localRow
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 4)
		row := localRow{name: parts[0]}
		if len(parts) > 1 {
			row.upstream = parts[1]
		}
		if len(parts) > 2 {
			row.track = parts[2]
		}
		if len(parts) > 3 {
			row.tip = strings.TrimSpace(parts[3])
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// remoteRow is one remote-tracking branch: its name with the "<remote>/"
// prefix stripped, and its tip commit.
type remoteRow struct {
	name string
	tip  string
}

// remoteBranches lists every branch under refs/remotes/<remoteName>, strips
// the "<remoteName>/" prefix, and skips the remote's synthetic HEAD ref.
//
// refs/remotes/<remote>/HEAD is a symref (to refs/remotes/<remote>/<default>)
// rather than a real branch — but %(refname:short) renders it as the bare
// remote name ("origin"), NOT "origin/HEAD" as its full refname would
// suggest. Filtering by full refname (not the abbreviated short form) is what
// actually catches it; a naive `name == "HEAD"` check after stripping the
// "<remote>/" prefix misses this entirely, since "origin" never carries that
// prefix to strip. Caught via a manual dry-run against this repo's own
// origin remote.
func (c *Client) remoteBranches(ctx context.Context, remoteName string) ([]remoteRow, error) {
	out, err := gitenv.Run(ctx, c.run, gitenv.Local, "for-each-ref",
		"--format=%(refname)%09%(refname:short)%09%(objectname)",
		"--", "refs/remotes/"+remoteName)
	if err != nil {
		return nil, fmt.Errorf("list remote branches: %w", err)
	}
	prefix := remoteName + "/"
	headRef := "refs/remotes/" + remoteName + "/HEAD"
	var rows []remoteRow
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		full := parts[0]
		if full == headRef {
			continue
		}
		short := full
		if len(parts) > 1 {
			short = parts[1]
		}
		row := remoteRow{name: strings.TrimPrefix(short, prefix)}
		if len(parts) > 2 {
			row.tip = parts[2]
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// worktrees maps each worktree-checked-out branch name to its worktree path,
// parsed from `git worktree list --porcelain`.
func (c *Client) worktrees(ctx context.Context) (map[string]string, error) {
	out, err := gitenv.Run(ctx, c.run, gitenv.Local, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, fmt.Errorf("list worktrees: %w", err)
	}
	result := make(map[string]string)
	var curPath string
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			curPath = strings.TrimPrefix(line, "worktree ")
		case strings.HasPrefix(line, "branch "):
			ref := strings.TrimPrefix(line, "branch ")
			name := strings.TrimPrefix(ref, "refs/heads/")
			if curPath != "" && name != "" {
				result[name] = curPath
			}
		case line == "":
			curPath = ""
		}
	}
	return result, nil
}

// currentWorktree returns the top of the worktree forgectl runs in, or ""
// when the working directory is in none (a bare repository's directory, or
// git failed). Prune must never remove that worktree: every later git call
// would run from a deleted directory (#1688).
func (c *Client) currentWorktree(ctx context.Context) string {
	out, err := gitenv.Run(ctx, c.run, gitenv.Local, "rev-parse", "--show-toplevel")
	if err != nil {
		slog.Debug("No current worktree found; none is excluded from pruning.", "error", err)
		return ""
	}
	return strings.TrimSpace(out)
}

// sameDir reports whether a and b name the same directory, as written or
// once symlinks are resolved: git can print a worktree's path and
// --show-toplevel in different forms (macOS's /var and /private/var).
func sameDir(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

// mergedLocally returns the set of branch names `git branch --merged
// <defaultBranch>` reports — the LOCAL-ancestry-only signal gotcha #1 warns
// against trusting alone. Note deliberately no "--" separator before
// defaultBranch: unlike a bare positional, `git branch --merged --
// <commit-ish>` is rejected by git itself ("malformed object name --"), since
// --merged's argument is a single commit-ish, not a pathspec list.
// defaultBranch is still guarded by sandbox.RejectOptionLike in Enumerate
// before this is ever called.
func (c *Client) mergedLocally(ctx context.Context, defaultBranch string) (map[string]bool, error) {
	out, err := gitenv.Run(ctx, c.run, gitenv.Local, "branch", "--merged", defaultBranch, "--format=%(refname:short)")
	if err != nil {
		return nil, fmt.Errorf("list locally-merged branches: %w", err)
	}
	set := make(map[string]bool)
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		set[line] = true
	}
	return set, nil
}

// detectDefaultBranch returns the repository's default branch, so the branch
// Enumerate protects is the real one and not an assumed "main" (#1686). It
// reads the remote's HEAD symref first (`git symbolic-ref
// refs/remotes/<remote>/HEAD`, set by clone and `git remote set-head`), then
// asks gh for the repository's defaultBranchRef, and falls back to "main".
// Each answer must look like a branch name (usableBranchName) or the next
// source is tried, so nothing odd reaches git argv or the protected check.
func (c *Client) detectDefaultBranch(ctx context.Context, remoteName string) string {
	slog.Debug("Preparing to detect the default branch.", "remote", remoteName)
	ref := "refs/remotes/" + remoteName + "/HEAD"
	if out, err := gitenv.Run(ctx, c.run, gitenv.Local, "symbolic-ref", "--quiet", "--short", ref); err == nil {
		name := strings.TrimPrefix(strings.TrimSpace(out), remoteName+"/")
		if usableBranchName(name) {
			slog.Debug("Successfully detected the default branch from the remote HEAD.", "branch", name)
			return name
		}
	}
	if out, err := c.run.Run(ctx, "gh", "repo", "view", "--json", "defaultBranchRef", "--jq", ".defaultBranchRef.name"); err == nil {
		name := strings.TrimSpace(out)
		if usableBranchName(name) {
			slog.Debug("Successfully detected the default branch from gh.", "branch", name)
			return name
		}
	}
	slog.Warn("Failed to detect the default branch; protecting the fallback.", "branch", fallbackDefaultBranch)
	return fallbackDefaultBranch
}

// usableBranchName reports whether s can be a git branch name: non-empty,
// not option-like, and free of whitespace, control runes and the characters
// git refuses in a ref (git check-ref-format).
func usableBranchName(s string) bool {
	if s == "" || strings.HasPrefix(s, "-") || strings.Contains(s, "..") {
		return false
	}
	for _, r := range s {
		if r <= ' ' || r == 0x7f || strings.ContainsRune("~^:?*[\\", r) {
			return false
		}
	}
	return true
}

// ghPRRow is the on-the-wire shape of one `gh pr list --json` row this
// package needs.
type ghPRRow struct {
	Number      int    `json:"number"`
	HeadRefName string `json:"headRefName"`
	HeadRefOid  string `json:"headRefOid"`
	BaseRefName string `json:"baseRefName"`
}

// prHeadsByState runs `gh pr list --state <state>` and returns its rows.
// state is a package-controlled literal ("open" or "merged"), never user
// input.
func (c *Client) prHeadsByState(ctx context.Context, state string) ([]ghPRRow, error) {
	out, err := c.run.Run(ctx, "gh", "pr", "list",
		"--state", state,
		"--json", "number,headRefName,headRefOid,baseRefName",
		"--limit", ghListLimit)
	if err != nil {
		// Categorical cause (#658): gh's stderr is host-chosen text.
		slog.Error("Failed to list PRs.", "state", state, "error", err)
		return nil, fmt.Errorf("gh pr list --state %s: %w", state, termsafe.Categorical("gh failed", err))
	}
	out = strings.TrimSpace(out)
	if out == "" {
		return nil, nil
	}
	var rows []ghPRRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		return nil, fmt.Errorf("parse gh pr list --state %s output: %w", state, err)
	}
	return rows, nil
}

// mergedOnServer reports whether every tip of branch name (its local and
// remote tips, whichever exist) is contained in the head commit of one of
// the PRs merged from that name. A name match alone is not enough: a fork
// PR can share the name, and a branch reused after its PR merged carries
// commits no merged PR has; deleting either with `-D` would lose them. A
// tip equal to a merged head is contained; otherwise `git merge-base
// --is-ancestor` decides, which covers a local branch left behind a head
// someone else pushed to. An unknown tip, or a head commit missing
// locally, counts as not contained.
func (c *Client) mergedOnServer(ctx context.Context, name string, tips, heads []string) bool {
	if len(tips) == 0 || len(heads) == 0 {
		return false
	}
	for _, tip := range tips {
		if !c.containedInAny(ctx, tip, heads) {
			slog.Debug("Merged PR head does not contain branch tip; not confirming merge.", "branch", name, "tip", tip)
			return false
		}
	}
	return true
}

// containedInAny reports whether commit tip is one of heads or an ancestor
// of one.
func (c *Client) containedInAny(ctx context.Context, tip string, heads []string) bool {
	if tip == "" {
		return false
	}
	for _, head := range heads {
		if tip == head {
			return true
		}
	}
	for _, head := range heads {
		if !isObjectID(tip) || !isObjectID(head) {
			continue
		}
		if _, err := gitenv.Run(ctx, c.run, gitenv.Local, "merge-base", "--is-ancestor", tip, head); err == nil {
			return true
		}
	}
	return false
}

// isObjectID reports whether s is a full hex object id (SHA-1 or SHA-256),
// so a value from gh's JSON can never reach git argv as an option.
func isObjectID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// nonEmptyLines counts the lines of s that are not blank.
func nonEmptyLines(s string) int {
	n := 0
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

// firstNonEmpty returns override if it's non-empty, else fallback.
func firstNonEmpty(override, fallback string) string {
	if override != "" {
		return override
	}
	return fallback
}
