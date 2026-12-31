// Package clean is the ops layer for `forgectl clean`: scan.go's pure walk
// finds reclaimable dep/build directories under --root; this file adds the
// two effects that need a seam — git dirty-tree detection (exec.Runner) and
// the actual on-disk deletion (os.RemoveAll, gated by
// sandbox.WithinWorkspace) — plus dry-run/apply orchestration. It knows
// nothing of Cobra — that decoupling is the house pattern (see internal/net,
// internal/branch, internal/docker).
//
// This file is PR-1 scope: dep/build-dir reclaim under --root. cache.go and
// docker.go are PR-2 (issue #4's follow-on): opt-in package-manager cache
// and docker prune, reached only through their OWN tool commands — never
// os.RemoveAll — so none of the guarantees below apply to them; they have
// no filesystem containment surface to protect in the first place.
//
// This file is delete-adjacent. Every os.RemoveAll call in it is preceded
// by:
//  1. Scan (scan.go) never having matched or descended into .git.
//  2. Scan never having followed a symlink out of --root.
//  3. A dirty-tree skip unless --force (gitDirty below).
//  4. A sandbox.WithinWorkspace containment re-check on the resolved path,
//     immediately before the one os.RemoveAll call in the package (delete
//     below) — never a shelled-out `rm -rf`.
package clean

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/gitenv"
	"github.com/cameronsjo/forgectl/internal/sandbox"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// defaultRootSubdir is appended to the user's home directory for New's
// built-in --root default, absent a --root flag or [clean] default_root.
const defaultRootSubdir = "Projects"

// Client scans and reclaims dep/build directories.
type Client struct {
	run exec.Runner

	home  string // resolved once at construction; "" if unresolvable
	root  string // fully resolved default root; "" if unresolvable and unconfigured
	types []Kind // default --type filter; empty means every Kind
}

// Option configures a Client at construction.
type Option func(*Client)

// WithRoot overrides the default root New derives from the user's home
// directory. root may use a leading ~/ — expanded against the resolved home
// directory the same way WithCleanConfig does.
func WithRoot(root string) Option {
	return func(c *Client) {
		if root != "" {
			c.root = expandTilde(root, c.home)
		}
	}
}

// WithTypes overrides the default --type filter New leaves empty (every
// Kind).
func WithTypes(types []Kind) Option {
	return func(c *Client) {
		if len(types) > 0 {
			c.types = types
		}
	}
}

// WithCleanConfig applies the [clean] config section, filling in any field
// left zero with New's built-in default rather than overwriting it.
func WithCleanConfig(cc config.CleanConfig) Option {
	return func(c *Client) {
		if cc.DefaultRoot != "" {
			c.root = expandTilde(cc.DefaultRoot, c.home)
		}
		if cc.DefaultType != "" {
			if k, err := ParseKind(cc.DefaultType); err == nil {
				c.types = []Kind{k}
			} else {
				slog.Warn("Ignoring invalid [clean] default_type in config.", "value", cc.DefaultType, "error", err)
			}
		}
	}
}

// New builds a Client over the given Runner. The default root is
// <home>/Projects; if the home directory can't be resolved, root is left
// empty and Clean requires an explicit CleanOptions.Root. A root that itself
// starts with ~ is refused in that case rather than read as a relative path
// named "~" under the working directory (see ScanReport).
func New(run exec.Runner, opts ...Option) *Client {
	return newWithHome(run, os.UserHomeDir, opts...)
}

// newWithHome is New with the home lookup injected.
func newWithHome(run exec.Runner, userHomeDir func() (string, error), opts ...Option) *Client {
	c := &Client{run: run}
	if home, err := userHomeDir(); err == nil && home != "" {
		c.home = home
		c.root = filepath.Join(home, defaultRootSubdir)
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// usesTilde reports whether path is a bare ~ or starts with ~/ — the forms
// expandTilde resolves against the home directory.
func usesTilde(path string) bool {
	return path == "~" || strings.HasPrefix(path, "~/")
}

// expandTilde expands a leading ~ or ~/ to home. Mirrors internal/config's
// and internal/launch's identical small helper — kept local per house
// convention (see internal/config/config.go's own comment on why) rather
// than introducing a shared util package for four lines of code.
func expandTilde(path, home string) string {
	if home == "" {
		return path
	}
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:])
	}
	return path
}

// CleanOptions configures Clean.
type CleanOptions struct {
	// Root overrides the Client's configured/default root for this call.
	Root string
	// Types overrides the Client's configured/default --type filter for this
	// call. Empty means every Kind.
	Types []Kind
	// OlderThan filters out targets newer than this. Zero means no filter.
	OlderThan time.Duration
	// Apply deletes reclaimable targets. false (the default) is a dry run:
	// Scan and classify only, os.RemoveAll is never called.
	Apply bool
	// Force skips the dirty-tree check (safety guarantee #3) — a project
	// with uncommitted changes is cleaned instead of skipped.
	Force bool
}

// Item is one scanned target plus what Clean decided/did with it.
type Item struct {
	Target

	// Skipped is true when the target was left alone — currently only ever
	// because its owning project's git tree is dirty and Force was false.
	Skipped    bool
	SkipReason string

	// Deleted is true only once os.RemoveAll actually succeeded (Apply
	// only). Err carries a failed delete attempt.
	Deleted bool
	Err     error
}

// Result is Clean's outcome: every target Scan found, tagged with what
// happened to it, plus running totals.
type Result struct {
	Items []Item

	// TotalScanned is the sum of every matched target's size, skipped or
	// not — what a full, unrestricted reclaim would free.
	TotalScanned int64
	// TotalReclaimable is the sum of every NON-skipped target's size — what
	// this call would delete (dry run) or attempted to delete (--apply).
	TotalReclaimable int64
	// TotalReclaimed is the sum of sizes for targets os.RemoveAll actually
	// succeeded on. Zero for a dry run by construction (Apply gates every
	// delete attempt) — never inferred from TotalReclaimable.
	TotalReclaimed int64
}

// Root is the root a scan with no --root reads: [clean] default_root, else
// <home>/Projects, tilde-expanded but not made absolute. "" when neither
// resolves.
func (c *Client) Root() string { return c.root }

// ScanReport resolves opts.Root/Types against the Client's defaults and runs
// Scan exactly once, with no dirty-tree check and no deletion. It exists so
// a caller that needs to show a preview before a confirmation prompt (the
// CLI) and then apply can hand the SAME Report to ApplyReport for both —
// otherwise a re-scan between preview and apply could see a filesystem that
// changed in between (a target added, removed, or resized), so what gets
// deleted would silently differ from what the user confirmed.
func (c *Client) ScanReport(opts CleanOptions) (resolvedRoot string, report Report, err error) {
	root := opts.Root
	if root == "" {
		root = c.root
	}
	if root == "" {
		return "", Report{}, fmt.Errorf("no root to scan: pass --root, set [clean] default_root, or ensure the home directory is resolvable")
	}
	if c.home == "" && usesTilde(root) {
		return "", Report{}, fmt.Errorf("root %s starts with ~ but the home directory is not resolvable: pass an absolute --root", termsafe.QuotePath(root))
	}
	root = expandTilde(root, c.home)

	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", Report{}, fmt.Errorf("resolve root %s: %w", termsafe.QuotePath(root), termsafe.Error(err))
	}
	// Resolve symlinks in root itself up front, once, so every containment
	// check downstream (Scan's walk, delete's WithinWorkspace re-check)
	// compares against the exact same real path.
	resolvedRoot, err = filepath.EvalSymlinks(absRoot)
	if err != nil {
		// A root that doesn't exist (or a dangling symlink) isn't a
		// reclaim-safety concern here: Scan below fails on a root it cannot
		// read or that is not a directory, so the caller still gets an
		// error rather than an empty report. Fall back to the unresolved
		// absolute path so that error names what the user asked for.
		resolvedRoot = absRoot
	}

	types := opts.Types
	if len(types) == 0 {
		types = c.types
	}

	slog.Debug("Preparing to scan for reclaimable directories.",
		"root", resolvedRoot, "types", types, "olderThan", opts.OlderThan)

	report, err = Scan(ScanOptions{
		Root:      resolvedRoot,
		Types:     types,
		OlderThan: opts.OlderThan,
	})
	if err != nil {
		slog.Error("Failed to scan for reclaimable directories.", "root", resolvedRoot, "error", err)
		return "", Report{}, fmt.Errorf("scan %s: %w", termsafe.QuotePath(resolvedRoot), termsafe.Error(err))
	}
	return resolvedRoot, report, nil
}

// Clean scans opts.Root (or the Client's configured default) for reclaimable
// dep/build dirs, skips anything inside a dirty git tree unless opts.Force,
// and — only when opts.Apply — deletes the rest, reporting actual reclaimed
// bytes. A dry run (the default) never calls os.RemoveAll; TotalReclaimed
// stays zero and every filesystem entry Scan found is left exactly as it
// was — asserted in clean_test.go against a real temp-dir fixture, not just
// documented here.
//
// Clean always scans fresh (via ScanReport) — callers that need a preview
// and a subsequent apply pass to see the identical target set (the CLI's
// confirm-then-delete flow) should call ScanReport once and use ApplyReport
// for both passes instead of calling Clean twice.
func (c *Client) Clean(ctx context.Context, opts CleanOptions) (Result, error) {
	resolvedRoot, report, err := c.ScanReport(opts)
	if err != nil {
		return Result{}, err
	}
	return c.ApplyReport(ctx, resolvedRoot, report, opts)
}

// Preview is the dry-run-only entry point: it scans the Client's configured
// root and --type filter once and classifies every target, and it has no way
// to request a delete. It takes no options on purpose, so a caller that must
// never delete (`forgectl status`) cannot be switched to apply by editing a
// literal at its call site; the one apply decision lives here, pinned by
// TestPreview_NeverDeletes.
func (c *Client) Preview(ctx context.Context) (resolvedRoot string, result Result, err error) {
	resolvedRoot, report, err := c.ScanReport(CleanOptions{})
	if err != nil {
		return "", Result{}, err
	}
	result, err = c.ApplyReport(ctx, resolvedRoot, report, CleanOptions{Apply: false})
	if err != nil {
		return "", Result{}, err
	}
	return resolvedRoot, result, nil
}

// ApplyReport classifies and — only when opts.Apply — deletes every target
// in an already-scanned report, against resolvedRoot (as returned by
// ScanReport). Splitting this out of Clean is what lets the CLI scan once,
// show a preview, confirm, then apply against that exact same target list.
func (c *Client) ApplyReport(ctx context.Context, resolvedRoot string, report Report, opts CleanOptions) (Result, error) {
	slog.Debug("Preparing to classify and apply scanned targets.",
		"root", resolvedRoot, "matched", len(report.Targets), "apply", opts.Apply, "force", opts.Force)

	result := Result{}
	// Memoized per project root: a project with several matched targets
	// (e.g. node_modules, dist, and dozens of __pycache__ directories) runs at
	// most one `git status` and one `git ls-files -z`, not one per target.
	skipCache := make(map[string]*projectSkipState)
	stateFor := func(projectRoot string) *projectSkipState {
		ps, ok := skipCache[projectRoot]
		if !ok {
			ps = &projectSkipState{}
			skipCache[projectRoot] = ps
		}
		return ps
	}

	for _, t := range report.Targets {
		item := Item{Target: t}
		result.TotalScanned += t.Size

		if !opts.Force && t.ProjectRoot != "" {
			ps := stateFor(t.ProjectRoot)
			if !ps.dirtyChecked {
				ps.dirtyChecked = true
				d, derr := gitDirty(ctx, c.run, t.ProjectRoot)
				switch {
				case derr != nil:
					// Safety guarantee #3, fail-safe direction: unable to
					// CONFIRM the tree is clean is treated as dirty, not as
					// clean. A `git status` failure (missing git binary,
					// corrupt repo, permissions, a repository git blocks on
					// past its deadline) must never silently downgrade to
					// "safe to delete". The reason says the state is unknown
					// rather than claiming it is dirty (#1005).
					slog.Warn("Could not confirm git tree is clean; skipping conservatively.",
						"project", t.ProjectRoot, "target", t.Path, "error", derr)
					ps.dirtyReason = unknownTreeSkipReason
				case d:
					ps.dirtyReason = dirtyTreeSkipReason
				}
			}
			if ps.dirtyReason != "" {
				item.Skipped = true
				item.SkipReason = ps.dirtyReason
				result.Items = append(result.Items, item)
				continue
			}
		}

		// A target holding tracked files is source the repository commits
		// (a vendored tree, a source build/), not a reclaimable output, so it
		// is skipped even under --force, which overrides only the dirty-tree
		// check. A failed check skips too (forgectl#1691).
		if t.ProjectRoot != "" {
			if reason := trackedSkipCached(ctx, c.run, stateFor(t.ProjectRoot), t); reason != "" {
				item.Skipped = true
				item.SkipReason = reason
				result.Items = append(result.Items, item)
				continue
			}
		}

		result.TotalReclaimable += t.Size

		if opts.Apply {
			if derr := c.delete(resolvedRoot, t.Path); derr != nil {
				item.Err = derr
				slog.Error("Failed to reclaim directory.", "path", t.Path, "error", derr)
			} else {
				item.Deleted = true
				result.TotalReclaimed += t.Size
				slog.Info("Successfully reclaimed directory.", "path", t.Path, "kind", t.Kind, "size", t.Size)
			}
		}
		result.Items = append(result.Items, item)
	}

	slog.Info("Successfully classified and applied scanned targets.",
		"root", resolvedRoot, "matched", len(report.Targets), "reclaimable", result.TotalReclaimable, "apply", opts.Apply)
	return result, nil
}

// delete removes target after re-validating it resolves to a path still
// inside root — safety guarantee #4. This is deliberate defense-in-depth on
// top of Scan already having refused to descend into .git or any symlinked
// directory: target came from our own Scan, but this is the ONE call in the
// package that actually mutates the filesystem, so it re-checks rather than
// trusting the caller. Always os.RemoveAll on a validated absolute path —
// never a shelled-out `rm -rf`.
func (c *Client) delete(root, target string) error {
	if containsGitComponent(target) {
		// Belt-and-suspenders: Scan can never produce a Target with a .git
		// path component (it refuses to descend into .git before ever
		// reaching the target-name match), but this is the last line of
		// defense before a real deletion, so the invariant is asserted here
		// too rather than trusted from upstream.
		return fmt.Errorf("refusing to delete %s: .git is never a reclaim target", termsafe.QuotePath(target))
	}
	// Scan never yields a symlink as a Target — it fs.SkipDirs every
	// symlinked directory during the walk. So if target IS a symlink right
	// now, that can only mean it was swapped in AFTER the scan (a
	// TOCTOU/race scenario, e.g. a local writer replacing a matched dir with
	// a symlink to some OTHER inside-root path between ScanReport and this
	// delete call). Refuse outright rather than resolving through it: an
	// earlier version of this guard resolved target and deleted the
	// resolved path, which closed an intermediate-component swap but opened
	// a narrower one — a swapped FINAL component would resolve to, and pass
	// WithinWorkspace for, a real inside-root directory the scan never
	// actually vetted (its own .git check ran against the ORIGINAL
	// contents). Refusing on Lstat here closes both directions without
	// following anything.
	if fi, err := os.Lstat(target); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to delete %s: became a symlink after scanning (possible race)", termsafe.QuotePath(target))
	}
	// Resolve once and use the SAME resolved path for both the containment
	// check and the removal itself. WithinWorkspace resolves symlinks
	// internally to decide safety, but calling os.RemoveAll on the
	// UNRESOLVED target afterward would leave a TOCTOU gap for any symlinked
	// INTERMEDIATE path component (target itself is already confirmed not
	// to be a symlink above). Falls back to the unresolved path on error
	// (e.g. target vanished mid-run), matching WithinWorkspace's own
	// fallback.
	resolved := target
	if r, err := filepath.EvalSymlinks(target); err == nil {
		resolved = r
	}
	if !sandbox.WithinWorkspace(root, resolved) {
		return fmt.Errorf("refusing to delete %s: resolves outside root %s", termsafe.QuotePath(target), termsafe.QuotePath(root))
	}

	slog.Debug("Preparing to reclaim directory.", "path", resolved)
	if err := os.RemoveAll(resolved); err != nil {
		return fmt.Errorf("remove %s: %w", termsafe.QuotePath(resolved), termsafe.Error(err))
	}
	return nil
}

// containsGitComponent reports whether any path component of target is
// literally ".git" — a stronger, path-component-aware version of "don't
// delete .git" than a basename check, so a hypothetical future caller can't
// hand delete a path like <root>/proj/.git/hooks and have only the basename
// checked.
func containsGitComponent(target string) bool {
	for _, part := range strings.Split(filepath.ToSlash(target), "/") {
		if part == ".git" {
			return true
		}
	}
	return false
}

// dirtyTreeSkipReason and unknownTreeSkipReason are why ApplyReport skips a
// target: its project's git status reported changes, or could not be read.
// trackedSkipReason and unknownTrackedSkipReason are why it skips a target
// that holds tracked files, or whose tracked files could not be listed.
const (
	dirtyTreeSkipReason      = "dirty/uncommitted git tree (pass --force to override)"
	unknownTreeSkipReason    = "git tree state unknown: git status failed or timed out (pass --force to override)"
	trackedSkipReason        = "holds git-tracked files"
	unknownTrackedSkipReason = "tracked files unknown: git ls-files failed or timed out"
)

// projectSkipState memoizes git dirty-tree and tracked-file listings per
// ProjectRoot across targets in one ApplyReport pass.
type projectSkipState struct {
	dirtyChecked   bool
	dirtyReason    string
	trackedChecked bool
	trackedFiles   []string // sorted, slash-separated index paths from `git ls-files -z`
	trackedErr     bool
}

// trackedSkipCached returns the reason to skip t when it holds files its
// project's repository tracks, or when that cannot be confirmed; "" when it
// holds none. The repository's index is listed at most once into ps.
func trackedSkipCached(ctx context.Context, run exec.Runner, ps *projectSkipState, t Target) string {
	if !ps.trackedChecked {
		ps.trackedChecked = true
		files, err := listTrackedFiles(ctx, run, t.ProjectRoot)
		if err != nil {
			slog.Warn("Could not list tracked files; skipping conservatively.",
				"project", t.ProjectRoot, "target", t.Path, "error", err)
			ps.trackedErr = true
		} else {
			ps.trackedFiles = files
		}
	}
	if ps.trackedErr {
		return unknownTrackedSkipReason
	}
	rel, err := filepath.Rel(t.ProjectRoot, t.Path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		slog.Warn("Could not relate target to project root; skipping conservatively.",
			"project", t.ProjectRoot, "target", t.Path, "error", err)
		return unknownTrackedSkipReason
	}
	if hasTrackedPath(ps.trackedFiles, filepath.ToSlash(rel)) {
		return trackedSkipReason
	}
	return ""
}

// listTrackedFiles lists every path tracked in dir's index with one local
// `git ls-files -z` call (`ls-files` reads only the index, running no hooks or
// clean filters) and returns the non-empty slash-separated entries sorted for
// binary search.
func listTrackedFiles(ctx context.Context, run exec.Runner, dir string) ([]string, error) {
	if gitenv.Blocks(dir) {
		return nil, errors.New("repository .git or HEAD is not a regular file")
	}
	bctx, cancel := gitenv.Bounded(ctx)
	defer cancel()
	out, err := gitenv.Run(bctx, run, gitenv.Local, "-C", dir, "ls-files", "-z")
	if err != nil {
		return nil, fmt.Errorf("git ls-files in %s: %w", termsafe.QuotePath(dir), termsafe.Error(err))
	}
	if out == "" {
		return nil, nil
	}
	parts := strings.Split(out, "\x00")
	files := parts[:0]
	for _, p := range parts {
		if p != "" {
			files = append(files, p)
		}
	}
	slices.Sort(files)
	return files, nil
}

// hasTrackedPath reports whether sorted index paths files contains relSlash
// itself (a gitlink or file) or any entry beneath relSlash/. Literal byte
// comparison matches glob metacharacters in directory names strictly as
// themselves.
func hasTrackedPath(files []string, relSlash string) bool {
	if len(files) == 0 || relSlash == "" {
		return false
	}
	if _, ok := slices.BinarySearch(files, relSlash); ok {
		return true
	}
	prefix := relSlash + "/"
	idx, _ := slices.BinarySearch(files, prefix)
	return idx < len(files) && strings.HasPrefix(files[idx], prefix)
}

// gitDirty runs `git status --porcelain` in dir and reports whether the
// working tree has any uncommitted changes (modified, staged, or untracked
// files) — safety guarantee #3. Mirrors internal/projects' gitStatus shape
// (git -C <dir> status --porcelain), re-implemented locally rather than
// imported: that function is unexported and returns a richer GitStatus
// (Modified/Untracked/Ahead counts) this package doesn't need — clean only
// ever needs a clean/dirty boolean.
func gitDirty(ctx context.Context, run exec.Runner, dir string) (bool, error) {
	// Unfiltered (#977): status would otherwise run the clean filter the
	// repository names on a stat-dirty file. A listing failure is an error,
	// which ApplyReport skips as unknown.
	out, err := gitenv.RunUnfiltered(ctx, run, gitenv.Bin, dir, "status", "--porcelain")
	if err != nil {
		return false, fmt.Errorf("git status --porcelain in %s: %w", termsafe.QuotePath(dir), termsafe.Error(err))
	}
	return strings.TrimSpace(out) != "", nil
}
