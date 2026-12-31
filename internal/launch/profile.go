package launch

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/cameronsjo/forgectl/internal/config"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// EffortLevels are the values Claude Code's `--effort` accepts, in ascending
// order. Read off `claude --help` on 2.1.221: "(low, medium, high, xhigh,
// max)". Exported so the error message and any future display share one list.
var EffortLevels = []string{"low", "medium", "high", "xhigh", "max"}

// Validate rejects harness-native settings Codex itself would refuse, and an
// effort level Claude Code would refuse.
//
// Effort is validated even for Codex and Pi profiles, where it is inert (only
// Claude's builders emit it). A typo that silently does nothing today becomes
// a live wrong value the moment a profile flips harness, and `effort` is new
// enough that no existing config can regress.
func (p Profile) Validate() error {
	if !isBuiltinHarness(p.Harness) {
		if p.Custom == nil {
			return fmt.Errorf("unsupported launch harness %s: want claude, codex, pi, or agy, or a name declared in [launch.harnesses]", termsafe.QuoteArgMax(p.Harness, 0))
		}
		if err := checkHarness(p.Harness, *p.Custom); err != nil {
			return err
		}
	}
	if p.Effort != "" && !oneOf(p.Effort, EffortLevels...) {
		return fmt.Errorf(
			"unsupported effort %s: want one of %s",
			termsafe.QuoteArgMax(p.Effort, 0), strings.Join(EffortLevels, ", "),
		)
	}
	// An empty permission_mode is a profile that does not set one (doctor's
	// effort check builds such a profile); only a value Claude Code would not
	// accept is refused here. The worker floor refuses empty too.
	// Custom is read only under a declared name: a caller that forces Harness to
	// claude may still carry the table of the profile it started from.
	declared := !isBuiltinHarness(p.Harness)
	if (p.Harness == "claude" || p.Harness == "agy" || declared) && p.PermissionMode != "" {
		if err := claudePermissionRank.check(p.PermissionMode); err != nil {
			return err
		}
	}
	if p.Harness == "agy" {
		if p.PermissionMode == "dontAsk" {
			return fmt.Errorf(`permission_mode "dontAsk" has no Antigravity CLI equivalent; use plan, default, manual, acceptEdits, auto, or bypassPermissions`)
		}
		if oneOf(strings.TrimSuffix(p.Model, "[1m]"), "opus", "sonnet", "haiku", "fable", "opusplan") {
			return fmt.Errorf(
				"cannot use Claude model %s with Antigravity CLI; remove model to use the agy default or set an Antigravity model id",
				termsafe.QuoteArgMax(p.Model, 0),
			)
		}
	}
	if declared {
		return checkMode(p.Harness, p.PermissionMode, p.Custom)
	}
	if p.Harness == "codex" {
		if oneOf(p.Model, "opus", "sonnet", "haiku") || strings.HasPrefix(p.Model, "claude-") {
			return fmt.Errorf(
				"Claude model %s cannot be used with Codex; remove model to use the Codex default or set a Codex model id",
				termsafe.QuoteArgMax(p.Model, 0),
			)
		}
		if err := codexApprovalRank.check(p.ApprovalPolicy); err != nil {
			return err
		}
		if err := codexSandboxRank.check(p.Sandbox); err != nil {
			return err
		}
	}
	return nil
}

func oneOf(value string, choices ...string) bool {
	for _, choice := range choices {
		if value == choice {
			return true
		}
	}
	return false
}

// Profile is the fully resolved posture for one working directory — the on-disk
// schema (config.LaunchConfig) reduced against the cwd.
type Profile struct {
	Harness string
	Model   string
	// Provider is Pi's provider selector. Empty deliberately emits no flag and
	// leaves Pi's own configured/default provider in charge.
	Provider string
	// Effort is the resolved `--effort` level, or "" to emit no flag at all and
	// let Claude Code's own default (settings.json effortLevel) apply. It is
	// derived from Model when neither layer of config sets it — see
	// EffortForModel.
	Effort string
	// EffortSource says where Effort came from: EffortConfigured,
	// EffortDerived, or "" when Effort is empty. SetEffort keeps the two in
	// step.
	EffortSource          string
	PermissionMode        string
	AllowDanger           bool
	AgySkipPermissions    bool
	AgySkipPermissionsSet bool
	ApprovalPolicy        string
	Sandbox               string
	Env                   map[string]string
	AddDir                []string
	Match                 string // original `match` of the winning project; "" when defaults-only

	// StrictMCP emits `--strict-mcp-config`, which makes Claude Code use ONLY
	// MCP servers passed via --mcp-config and ignore every discovered MCP
	// configuration. It is a security control for the clean-room review, where
	// the workspace holds a third party's checkout: a `.mcp.json` there is
	// executed at session start, before the agent calls any tool, so plan mode
	// and the reviewer's allowlist are both downstream of it.
	//
	// Deliberately NOT surfaced in config and NOT defaulted on: it is set by the
	// review dispatch alone (internal/pr launchInline). An operator's ordinary
	// `forgectl launch` must keep its MCP servers — flipping this globally would
	// strip every user's tools with no error message.
	//
	// Claude-only. Codex has no equivalent flag and launchCodex builds a fresh
	// Profile that never sets this, so it cannot silently no-op there.
	StrictMCP bool

	// Custom is the [launch.harnesses] table behind Harness, or nil for a
	// built-in or undeclared one.
	Custom *config.LaunchHarness
}

// The values of Profile.EffortSource, and of effort_source in `launch which
// --json`.
const (
	// EffortConfigured is a level some layer of config set.
	EffortConfigured = "configured"
	// EffortDerived is the level EffortForModel gives the resolved model.
	EffortDerived = "derived"
)

// SetEffort sets the effort to explicit or, when that is empty, to the level
// derived from p.Model, and records which one it was. Set the model first.
func (p *Profile) SetEffort(explicit string) {
	p.Effort, p.EffortSource = explicit, EffortConfigured
	if explicit == "" {
		p.Effort, p.EffortSource = EffortForModel(p.Model), EffortDerived
	}
	if p.Effort == "" {
		p.EffortSource = ""
	}
}

// Built-in fallbacks applied when a value is set neither by a project nor by
// [launch.defaults] — and the entire posture when no config exists.
//
// builtinSandbox is "read-only" because it is the Codex analogue of
// builtinPermissionMode's "plan": launch always starts in a posture that
// cannot write. A bare `harness = "codex"` with nothing else set must not hand
// `forgectl launch "<prompt>"` unattended write access to the whole checkout —
// "workspace-write" is an explicit opt-up, exactly like allow_danger.
const (
	builtinHarness        = "claude"
	builtinModel          = "opus"
	builtinPermissionMode = "plan"
	builtinAllowDanger    = true
	builtinApprovalPolicy = "on-request"
	builtinSandbox        = "read-only"
)

// ErrHomeUnresolved reports that the launch config uses a home-relative path
// ("~" or "~/...") but the home directory cannot be determined.
var ErrHomeUnresolved = errors.New("launch: the home directory cannot be resolved")

// Resolve picks the profile for cwd: it resolves symlinks best-effort in the
// cwd and in each project match path, makes the cwd absolute, then applies the
// pure resolution against the launch config. A match path that cannot be
// resolved is matched lexically and warned about, never dropped silently. A
// match path that goes through a symlink inside a git worktree is not followed:
// that block does not apply. A warning names the symlink only when following
// it would have put the cwd under the block (physicalMatch).
//
// The cwd's symlinks are resolved without that check, on purpose: the session
// runs in the physical directory, so the posture is chosen for where it really
// runs. A repo symlink can only move the cwd to its target, where the target's
// own block (or [launch.defaults]) applies; it cannot make a block cover more.
//
// The home directory is looked up only when the config needs it (a project
// match or an add_dir that starts with "~"). Where it is needed and cannot be
// found, Resolve fails rather than matching with an empty home: a project
// block that silently stops matching would launch under the defaults instead,
// and the defaults can be the looser posture. A config with no home-relative
// paths launches exactly as before, home or no home.
func Resolve(lc config.LaunchConfig, cwd string) (Profile, error) {
	return resolveWithHome(lc, cwd, os.UserHomeDir)
}

// resolveMatched is Resolve that also returns the [[launch.project]] block it
// applied, or nil. The worker profile reads that block's own values, not the
// merged profile, so a field the block leaves unset is told apart from one
// [launch.defaults] filled. One normalization and one match serve both.
func resolveMatched(lc config.LaunchConfig, cwd string, userHome func() (string, error)) (Profile, *config.LaunchProject, error) {
	home, err := homeIfNeeded(userHome, usesHome(lc.Defaults.AddDir) || projectsUseHome(lc.Projects))
	if err != nil {
		return Profile{}, nil, err
	}
	norm := normalizeCWD(cwd)
	// Resolve each match path's symlinks so a block written through a symlink
	// still matches the physical cwd normalizeCWD produced. One match is chosen
	// here and handed to resolveWithWin, so the profile and the returned block
	// agree and the warning fires once. Component Lstats are memoized across the
	// project loop so shared ancestors are probed once per Resolve call.
	win := matchProject(lc, norm, home, newMatchPathResolver().physicalMatch)
	return resolveWithWin(lc, home, win), win, nil
}

// matchProject is the longest project match for an already normalized cwd.
// With physical set, each match path's symlinks are resolved best-effort first
// so a block written through a symlink still matches the physical cwd; a block
// physical refuses (ok false) is skipped. A nil physical keeps the comparison
// lexical — the pure resolve core the profile tests exercise directly.
func matchProject(lc config.LaunchConfig, cwd, home string, physical func(path, cwd string) (string, bool)) *config.LaunchProject {
	best := -1
	var win *config.LaunchProject
	for i := range lc.Projects {
		if lc.Projects[i].Match == "" {
			continue
		}
		m := filepath.Clean(expandTilde(lc.Projects[i].Match, home))
		if physical != nil {
			var ok bool
			if m, ok = physical(m, cwd); !ok {
				continue
			}
		}
		if covers(m, cwd) {
			if len(m) > best {
				best = len(m)
				win = &lc.Projects[i]
			}
		}
	}
	return win
}

// covers reports whether a block matching dir applies in cwd: dir itself or
// anything below it. The filesystem root covers only itself.
func covers(dir, cwd string) bool {
	return cwd == dir || strings.HasPrefix(cwd, dir+string(filepath.Separator))
}

// physicalMatch resolves a project match path's symlinks best-effort.
//
// A path that cannot be resolved is returned unchanged and warned about: the
// block still gets its lexical chance to match rather than silently falling
// through to [launch.defaults]. The warning keeps launch working when a
// configured directory is temporarily absent while still telling the operator
// why a symlinked match did not take.
//
// A path that goes through a symlink inside a git worktree is refused (ok
// false): the block does not apply. The warning naming the symlink, and the
// one for a worktree check that failed, fire only when following it would
// have put cwd under the block, so a launch the block could never cover
// stays quiet (forgectl#1571).
// Content a repository can commit must not choose what a block covers — a
// committed `scratch -> ..` would otherwise widen a block written for
// `<repo>/scratch` (say with allow_danger) to the whole repo (forgectl#1042).
// A symlink outside every worktree, such as a moved `~/src`, is followed.
func physicalMatch(path, cwd string) (string, bool) {
	return newMatchPathResolver().physicalMatch(path, cwd)
}

func (r *matchPathResolver) physicalMatch(path, cwd string) (string, bool) {
	if !filepath.IsAbs(path) {
		// Never matches the absolute cwd; say so rather than let a block
		// that tightens posture silently not apply (forgectl#1700).
		slog.Warn("launch: project match path is relative and never matches; write it absolute or starting with ~/",
			"path", termsafe.QuotePath(path))
		return "", false
	}
	resolved, err := r.resolve(path)
	if err != nil {
		var inRepo *repoSymlinkError
		if errors.As(err, &inRepo) {
			if !wouldCover(path, cwd) {
				return "", false
			}
			if inRepo.cause != nil {
				slog.Warn("launch: project match path goes through a symlink that may be inside a git worktree; not following it, so the block does not apply",
					"path", termsafe.QuotePath(path),
					"symlink", termsafe.QuotePath(inRepo.link),
					"error", inRepo.cause)
				return "", false
			}
			slog.Warn("launch: project match path goes through a symlink inside a git worktree; not following it, so the block does not apply",
				"path", termsafe.QuotePath(path),
				"symlink", termsafe.QuotePath(inRepo.link),
				"worktree", termsafe.QuotePath(inRepo.worktree))
			return "", false
		}
		slog.Warn("launch: project match path cannot be resolved; matching it lexically",
			"path", termsafe.QuotePath(path), "error", err)
		return path, true
	}
	return resolved, true
}

// wouldCover reports whether following path's symlinks would put cwd under
// it: whether a refused block would have applied to this launch. A path the
// kernel cannot resolve counts as covering, so the warning errs toward
// showing.
func wouldCover(path, cwd string) bool {
	followed, err := filepath.EvalSymlinks(path)
	if err != nil {
		return true
	}
	return covers(followed, cwd)
}

// maxMatchSymlinks bounds the symlinks one match path may follow, so a link
// loop ends in an error rather than a hang. It mirrors Linux's MAXSYMLINKS.
const maxMatchSymlinks = 40

// RefusedMatch is a [[launch.project]] block that would have applied in the
// working directory but does not, because its match goes through a symlink
// inside a git worktree (physicalMatch). As with that warning, a refused path
// that cannot be followed at all is listed from every directory.
type RefusedMatch struct {
	Match   string // as configured
	Symlink string // the symlink that was not followed
	// Worktree is the git worktree holding the symlink. It is empty when Err
	// is set: the check failed, so a worktree could not be ruled out.
	Worktree string
	Err      error
}

// RefusedMatches lists the blocks refused for cwd, in config order: the same
// ones Resolve warns about, for `launch which` to report. It logs nothing.
func RefusedMatches(lc config.LaunchConfig, cwd string) ([]RefusedMatch, error) {
	home, err := homeIfNeeded(os.UserHomeDir, projectsUseHome(lc.Projects))
	if err != nil {
		return nil, err
	}
	norm := normalizeCWD(cwd)
	resolver := newMatchPathResolver()
	var out []RefusedMatch
	for _, p := range lc.Projects {
		path := filepath.Clean(expandTilde(p.Match, home))
		if p.Match == "" || !filepath.IsAbs(path) {
			continue
		}
		var inRepo *repoSymlinkError
		if _, err := resolver.resolve(path); errors.As(err, &inRepo) && wouldCover(path, norm) {
			out = append(out, RefusedMatch{Match: p.Match, Symlink: inRepo.link, Worktree: inRepo.worktree, Err: inRepo.cause})
		}
	}
	return out, nil
}

// repoSymlinkError reports a symlink inside a git worktree on a match path.
// A non-nil cause means the check itself failed, and the link is refused
// because a worktree around it could not be ruled out.
type repoSymlinkError struct {
	link     string // the symlink, spelled from its physical parent
	worktree string // the directory holding the .git that encloses it
	cause    error
}

func (e *repoSymlinkError) Error() string {
	if e.cause != nil {
		return fmt.Sprintf("cannot tell whether symlink %s is inside a git worktree: %v", e.link, e.cause)
	}
	return fmt.Sprintf("symlink %s is inside the git worktree at %s", e.link, e.worktree)
}

type lstatMemo struct {
	symlink bool
	err     error
}

type worktreeMemo struct {
	worktree string
	inRepo   bool
	err      error
}

type readlinkMemo struct {
	target string
	err    error
}

// matchPathResolver memoizes component Lstat, Readlink, and enclosing-worktree
// checks across one project-matching pass so shared prefixes (e.g.
// /Users/name/Projects/…) are probed once per Resolve or RefusedMatches call
// instead of once per configured project.
type matchPathResolver struct {
	lstatFn   func(string) (fs.FileInfo, error)
	stats     map[string]lstatMemo
	worktrees map[string]worktreeMemo
	links     map[string]readlinkMemo
}

func newMatchPathResolver() *matchPathResolver {
	return newMatchPathResolverWith(os.Lstat)
}

func newMatchPathResolverWith(lstatFn func(string) (fs.FileInfo, error)) *matchPathResolver {
	return &matchPathResolver{
		lstatFn:   lstatFn,
		stats:     make(map[string]lstatMemo, 32),
		worktrees: make(map[string]worktreeMemo),
		links:     make(map[string]readlinkMemo),
	}
}

func (r *matchPathResolver) lstat(path string) (symlink bool, err error) {
	if m, ok := r.stats[path]; ok {
		return m.symlink, m.err
	}
	fi, err := r.lstatFn(path)
	if err == nil {
		symlink = fi.Mode()&os.ModeSymlink != 0
	}
	r.stats[path] = lstatMemo{symlink: symlink, err: err}
	return symlink, err
}

func (r *matchPathResolver) worktree(dir string) (string, bool, error) {
	if m, ok := r.worktrees[dir]; ok {
		return m.worktree, m.inRepo, m.err
	}
	wt, inRepo, err := findWorktree(dir)
	r.worktrees[dir] = worktreeMemo{worktree: wt, inRepo: inRepo, err: err}
	return wt, inRepo, err
}

func (r *matchPathResolver) readlink(path string) (string, error) {
	if m, ok := r.links[path]; ok {
		return m.target, m.err
	}
	target, err := os.Readlink(path)
	r.links[path] = readlinkMemo{target: target, err: err}
	return target, err
}

// resolveMatchPath is filepath.EvalSymlinks for a match path, walked one
// component at a time so each symlink's location can be checked before it is
// followed. A symlink whose parent directory lies inside a git worktree stops
// the walk with a *repoSymlinkError. A relative path is returned unchanged: it
// can never prefix the absolute cwd, and resolving it against forgectl's own
// working directory would only make it match somewhere unintended.
//
// The walk is written for Unix. On Windows, which is not a release target, it
// differs from EvalSymlinks for a drive-less rooted link target, a junction
// (reported as ModeIrregular, so it is not followed), and a short or
// differently cased name. Each makes a block miss rather than cover more.
//
// Only git marks a repository here (enclosingWorktree looks for .git). A
// symlink in a Mercurial, Jujutsu or Sapling repository with no .git, or in a
// home directory tracked by a bare git repository, is followed.
func resolveMatchPath(path string) (string, error) {
	return newMatchPathResolver().resolve(path)
}

func (r *matchPathResolver) resolve(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return path, nil
	}
	sep := string(filepath.Separator)
	vol := filepath.VolumeName(path)
	root := vol + sep
	cur := root
	pending := splitPath(path[len(vol):])
	followed := 0
	for len(pending) > 0 {
		name := pending[0]
		pending = pending[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			// cur is physical (every symlink before it was resolved), so its
			// lexical parent is its real parent.
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, name)
		isSymlink, err := r.lstat(next)
		if err != nil {
			return "", err
		}
		if !isSymlink {
			cur = next
			continue
		}
		wt, inRepo, err := r.worktree(cur)
		if err != nil {
			// Cannot tell whether a repo holds this link: refuse it.
			return "", &repoSymlinkError{link: next, cause: err}
		}
		if inRepo {
			return "", &repoSymlinkError{link: next, worktree: wt}
		}
		followed++
		if followed > maxMatchSymlinks {
			return "", fmt.Errorf("too many symlinks resolving %s", path)
		}
		target, err := r.readlink(next)
		if err != nil {
			return "", err
		}
		if tvol := filepath.VolumeName(target); filepath.IsAbs(target) {
			cur = tvol + sep
			target = target[len(tvol):]
		}
		pending = append(splitPath(target), pending...)
	}
	return cur, nil
}

// splitPath splits p on the separator, keeping "." and ".." components so the
// walk can apply ".." after the symlinks before it are resolved, as the
// kernel does.
func splitPath(p string) []string {
	return strings.Split(p, string(filepath.Separator))
}

// findWorktree is enclosingWorktree, swappable so a test can make the check
// fail without filesystem permissions it may not be able to drop.
var findWorktree = enclosingWorktree

// enclosingWorktree reports the nearest directory at or above dir that holds
// a .git entry (a directory in a clone, a file in a linked worktree or
// submodule). dir must be physical. An Lstat error other than not-exist is
// returned, so the caller can refuse rather than guess.
func enclosingWorktree(dir string) (string, bool, error) {
	for d := dir; ; {
		_, err := os.Lstat(filepath.Join(d, ".git"))
		if err == nil {
			return d, true, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", false, err
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", false, nil
		}
		d = parent
	}
}

// normalizeCWD resolves cwd's symlinks best-effort and makes it absolute and
// clean, as project matching expects. When cwd is absolute and resolves on
// disk, the physical path is staged in lastResolvedCWD so the immediately
// following settingsRoot check in BuildInvocation or `launch which` reuses it
// without walking cwd's components a second time.
func normalizeCWD(cwd string) string {
	clean := filepath.Clean(cwd)
	resolved := clean
	if r, err := evalCWDSymlinks(clean); err == nil {
		resolved = r
		if filepath.IsAbs(clean) {
			lastResolvedCWD.Store(&cwdSymlinkResolution{
				clean:    clean,
				resolved: filepath.Clean(r),
			})
		}
	}
	if abs, err := filepath.Abs(resolved); err == nil {
		resolved = abs
	}
	return filepath.Clean(resolved)
}

// resolveWithHome is Resolve with the home lookup injected.
func resolveWithHome(lc config.LaunchConfig, cwd string, userHome func() (string, error)) (Profile, error) {
	p, _, err := resolveMatched(lc, cwd, userHome)
	return p, err
}

// DefaultsProfile resolves [launch.defaults] alone (no project matching), for
// display by `forgectl config`. Built-in fallbacks are applied. Only the
// defaults' own add_dir can need home; on ErrHomeUnresolved the returned
// profile is still the defaults with those entries left unexpanded, good for
// display and not for launching.
func DefaultsProfile(lc config.LaunchConfig) (Profile, error) {
	return defaultsProfileWithHome(lc, os.UserHomeDir)
}

func defaultsProfileWithHome(lc config.LaunchConfig, userHome func() (string, error)) (Profile, error) {
	home, err := homeIfNeeded(userHome, usesHome(lc.Defaults.AddDir))
	p := defaultsProfile(lc.Defaults, home)
	explicitEffort := lc.Defaults.Effort
	// [launch.defaults.<harness>] overrides the top-level scalars for the
	// default harness. nil (no block) leaves p exactly as defaultsProfile
	// built it. Effort is re-derived against the possibly-overridden model.
	if hd := lc.Defaults.HarnessDefaults(p.Harness); hd != nil {
		p = overlayHarnessDefaults(p, hd)
		if hd.Effort != "" {
			explicitEffort = hd.Effort
		}
		p.SetEffort(explicitEffort)
	}
	return withDeclaredHarness(p, lc, explicitEffort), err
}

// overlayHarnessDefaults overrides p's posture scalars with the non-empty
// fields of a [launch.defaults.<harness>] block, so a per-harness default wins
// over the top-level [launch.defaults] scalar. Effort is not set here: the
// caller feeds it into the single final effort derivation (against the model
// this may have just changed), so a per-harness model re-derives its level.
func overlayHarnessDefaults(p Profile, hd *config.LaunchHarnessDefaults) Profile {
	if hd == nil {
		return p
	}
	if hd.Model != "" {
		p.Model = hd.Model
	}
	if hd.Provider != "" {
		p.Provider = hd.Provider
	}
	if hd.PermissionMode != "" {
		p.PermissionMode = hd.PermissionMode
	}
	if hd.AllowDanger != nil {
		p.AllowDanger = *hd.AllowDanger
	}
	if hd.ApprovalPolicy != "" {
		p.ApprovalPolicy = hd.ApprovalPolicy
	}
	if hd.Sandbox != "" {
		p.Sandbox = hd.Sandbox
	}
	return p
}

// overlayProjectPosture overrides p's posture scalars with the ones the matched
// project block sets itself. A nil win changes nothing. The model is not here:
// a `--harness` switch keeps the rest of a project's posture but not its model.
func overlayProjectPosture(p Profile, win *config.LaunchProject) Profile {
	if win == nil {
		return p
	}
	if win.Provider != "" {
		p.Provider = win.Provider
	}
	if win.PermissionMode != "" {
		p.PermissionMode = win.PermissionMode
	}
	if win.AllowDanger != nil {
		p.AllowDanger = *win.AllowDanger
	}
	if win.ApprovalPolicy != "" {
		p.ApprovalPolicy = win.ApprovalPolicy
	}
	if win.Sandbox != "" {
		p.Sandbox = win.Sandbox
	}
	return p
}

// CheckHome reports ErrHomeUnresolved when any home-relative path in lc (a
// defaults or project add_dir, or a project match) cannot be expanded. It is
// for display surfaces that show a profile without resolving one.
func CheckHome(lc config.LaunchConfig) error {
	_, err := homeIfNeeded(os.UserHomeDir, usesHome(lc.Defaults.AddDir) || projectsUseHome(lc.Projects) || rolesUseHome(lc.Roles))
	return err
}

// homeIfNeeded looks the home directory up only when needed, so a config
// without home-relative paths never depends on it.
func homeIfNeeded(userHome func() (string, error), needed bool) (string, error) {
	if !needed {
		return "", nil
	}
	home, err := userHome()
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrHomeUnresolved, err)
	}
	return home, nil
}

func usesHome(paths []string) bool {
	for _, p := range paths {
		if p == "~" || strings.HasPrefix(p, "~/") {
			return true
		}
	}
	return false
}

func projectsUseHome(ps []config.LaunchProject) bool {
	for i := range ps {
		if usesHome([]string{ps[i].Match}) || usesHome(ps[i].AddDir) {
			return true
		}
	}
	return false
}

// resolve is the pure resolution: fixed home, already-clean absolute cwd. It is
// the risk-bearing core and is exercised directly by the tests. It matches
// lexically; resolveMatched is the production path, and resolves match-path
// symlinks there so a match written through a symlink still applies.
func resolve(lc config.LaunchConfig, cwd, home string) Profile {
	return resolveWithWin(lc, home, matchProject(lc, cwd, home, nil))
}

// resolveWithWin is the pure merge of [launch.defaults] with an already-chosen
// winning project block (or nil). Splitting the match out is what lets
// resolveMatched hand in the same physical match it returns, so the profile and
// the returned block never disagree about which project won.
func resolveWithWin(lc config.LaunchConfig, home string, win *config.LaunchProject) Profile {
	p := defaultsProfile(lc.Defaults, home)

	// Finalize the harness first — a project block may switch it — so the
	// per-harness defaults overlaid next belong to the harness that actually
	// launches, not the top-level default harness.
	if win != nil && win.Harness != "" {
		if win.Harness != p.Harness && win.Model == "" {
			p.Model = builtinModelForHarness(win.Harness)
		}
		p.Harness = win.Harness
	}

	// [launch.defaults.<harness>] sits between the top-level scalars and the
	// project block: it overrides the former, the project block below overrides
	// it. nil (no block) is a no-op, so configs without per-harness defaults
	// resolve exactly as before.
	hd := lc.Defaults.HarnessDefaults(p.Harness)
	p = overlayHarnessDefaults(p, hd)

	if win != nil {
		if win.Model != "" {
			p.Model = win.Model
		}
		p = overlayProjectPosture(p, win)
		if win.AgySkipPermissions != nil {
			p.AgySkipPermissions = *win.AgySkipPermissions
			p.AgySkipPermissionsSet = true
		}
		p.Env = mergeEnv(p.Env, win.Env)
		p.AddDir = dedupe(append(p.AddDir, expandAll(win.AddDir, home)...))
		p.Match = win.Match
	}

	// Effort derivation is the LAST statement, and it runs against the FINAL
	// model — so a project block (or a per-harness block) overriding only
	// `model` re-derives its level instead of inheriting one chosen for the
	// defaults' model. The explicit value is recomputed from the raw config
	// rather than read back off p, so the precedence is spelled in one place:
	// top-level < per-harness < project block.
	explicitEffort := lc.Defaults.Effort
	if hd != nil && hd.Effort != "" {
		explicitEffort = hd.Effort
	}
	if win != nil && win.Effort != "" {
		explicitEffort = win.Effort
	}
	p.SetEffort(explicitEffort)
	return withDeclaredHarness(p, lc, explicitEffort)
}

// withDeclaredHarness attaches the [launch.harnesses] table p.Harness names,
// if any. Such a harness gets only an effort the config set: EffortForModel's
// levels were measured on Claude Code's models.
func withDeclaredHarness(p Profile, lc config.LaunchConfig, explicitEffort string) Profile {
	if p.Custom = declaredHarness(lc, p.Harness); p.Custom != nil {
		p.Effort, p.EffortSource = explicitEffort, ""
		if explicitEffort != "" {
			p.EffortSource = EffortConfigured
		}
	}

	return p
}

// defaultsProfile applies built-in fallbacks over [launch.defaults], with no
// project matching. Shared by resolve and DefaultsProfile.
func defaultsProfile(d config.LaunchDefaults, home string) Profile {
	harness := firstNonEmpty(d.Harness, builtinHarness)
	p := Profile{
		Harness:               harness,
		Model:                 firstNonEmpty(d.Model, builtinModelForHarness(harness)),
		Provider:              d.Provider,
		PermissionMode:        firstNonEmpty(d.PermissionMode, builtinPermissionMode),
		AllowDanger:           boolOr(d.AllowDanger, builtinAllowDanger),
		AgySkipPermissions:    boolOr(d.AgySkipPermissions, false),
		AgySkipPermissionsSet: d.AgySkipPermissions != nil,
		ApprovalPolicy:        firstNonEmpty(d.ApprovalPolicy, builtinApprovalPolicy),
		Sandbox:               firstNonEmpty(d.Sandbox, builtinSandbox),
		Env:                   mergeEnv(nil, d.Env),
		AddDir:                expandAll(d.AddDir, home),
	}
	// Last statement, against the final model — the same ordering resolve
	// relies on, and the reason both derive here rather than in the exported
	// Resolve/DefaultsProfile wrappers: this is the core the tests exercise
	// directly, so deriving one level up would leave every merge test seeing
	// an empty Effort.
	//
	// resolve DISCARDS this line's result unconditionally, recomputing the same
	// formula against the final model — it merely lands on the same value when
	// no project block matched. That is deliberate, not redundancy to collapse:
	// once a layer above overrides Model or Effort, only the raw config says
	// what the level should be.
	p.SetEffort(d.Effort)
	return p
}

// EffortForModel maps a model alias to the reasoning effort that suits it, or
// "" when the model is unmapped. It is pure, and it is the last word in both
// resolve and defaultsProfile — so a project block overriding only `model`
// re-derives its level, rather than inheriting one chosen for a different
// model.
//
// The mapping is deliberately alias-only and deliberately incomplete. Claude
// Code accepts a full model id (claude-opus-5) and other aliases (haiku,
// opusplan) here too, but the effort semantics of those are unverified, and
// guessing a level is worse than emitting no flag: "" leaves the user's
// settings.json effortLevel in charge, which is exactly the pre-existing
// behavior. Adding an entry is a claim that the level was measured on that
// model. opusplan is excluded on purpose — it runs opus for planning and
// sonnet for execution, and this mapping puts those two at DIFFERENT levels,
// so there is no single honest answer for the pair.
//
// The "[1m]" suffix is stripped first. Claude Code 2.1.221 accepts opus[1m],
// sonnet[1m], fable[1m], and opusplan[1m]; the suffix selects the 1M-token
// context window, not a different model, so effort carries over unchanged.
// Matching the bare alias only would silently drop a 1M-context launch to no
// flag at all — the one failure mode that looks identical to working.
func EffortForModel(model string) string {
	switch strings.TrimSuffix(model, "[1m]") {
	case "sonnet":
		return "high"
	case "opus", "fable":
		return "medium"
	default:
		return ""
	}
}

func builtinModelForHarness(harness string) string {
	if harness == "claude" {
		return builtinModel
	}
	return ""
}

// DefaultModelFor exposes the built-in model for a harness, for callers that
// must re-derive it after forcing a harness — the clean-room review, which
// dispatches claude regardless of the user's ambient profile and so cannot
// carry a Codex model id across.
func DefaultModelFor(harness string) string { return builtinModelForHarness(harness) }

// RelativeMatches returns every non-empty [[launch.project]] match that is
// neither absolute nor ~-relative (`~` or `~/…`), in config order. Such a
// match is compared against the absolute working directory and never matches,
// so the block it guards never applies; `launch doctor` fails on each one.
// `~user/…` is listed too: the launcher does not expand another user's home.
func RelativeMatches(lc config.LaunchConfig) []string {
	var out []string
	for _, p := range lc.Projects {
		m := p.Match
		if m == "" || m == "~" || strings.HasPrefix(m, "~/") || filepath.IsAbs(m) {
			continue
		}
		out = append(out, m)
	}
	return out
}

// expandTilde expands a leading ~ or ~/ to the home directory. A bare "~user"
// form is left untouched (the launcher does not resolve other users' homes).
func expandTilde(path, home string) string {
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:])
	}
	return path
}

// expandAll tilde-expands and cleans each entry.
func expandAll(dirs []string, home string) []string {
	if len(dirs) == 0 {
		return nil
	}
	out := make([]string, len(dirs))
	for i, d := range dirs {
		out[i] = filepath.Clean(expandTilde(d, home))
	}
	return out
}

// dedupe drops repeats while preserving first-seen order.
func dedupe(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := in[:0]
	for _, s := range in {
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// mergeEnv returns base with over layered on top (over wins on collision).
func mergeEnv(base, over map[string]string) map[string]string {
	if len(base) == 0 && len(over) == 0 {
		return nil
	}
	out := make(map[string]string, len(base)+len(over))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range over {
		out[k] = v
	}
	return out
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func boolOr(p *bool, def bool) bool {
	if p != nil {
		return *p
	}
	return def
}

// SortedEnvKeys returns the profile env keys in deterministic order, for
// display. Go randomises map iteration, so `forgectl launch which` would
// otherwise reorder its env row run to run. Env assembly for the exec does not
// come through here — MergeEnv sorts its own output.
func SortedEnvKeys(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
