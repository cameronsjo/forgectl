package projects

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	neturl "net/url"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/ghcache"
	"github.com/cameronsjo/forgectl/internal/gitenv"
	"github.com/cameronsjo/forgectl/internal/githubauth"
	"github.com/cameronsjo/forgectl/internal/pr"
	"github.com/cameronsjo/forgectl/internal/redact"
	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// fanOut applies f to every element of in, bounded to discoverConcurrency()
// concurrent workers, and returns the results in input order. Each worker
// writes to its own out[i] — distinct-index writes are race-free without a
// mutex, so no post-sort is needed to recover input order.
//
// The semaphore acquire (`sem <- struct{}{}`) sits in the loop BEFORE the
// `go` statement, deliberately: that bounds the number of live goroutines,
// not just the number doing work at once. Moving the acquire inside the
// goroutine would still cap concurrent f calls correctly, but every one of
// len(in) goroutines would be created up front — at 10k candidates that's
// 8 live stacks vs. 10,000, not a cosmetic difference.
//
// fanOut does not check ctx for cancellation itself — a cancelled context
// still runs every f to completion and returns a full-length result with a
// nil error. This matches the serial loop it replaced, which had the same
// property, and nothing in the current call sites cancels these commands
// mid-flight; a future caller that needs early-exit-on-cancel would need to
// add that here.
func fanOut[I, O any](in []I, f func(I) O) []O {
	out := make([]O, len(in))
	sem := make(chan struct{}, discoverConcurrency())
	var wg sync.WaitGroup
	for i, item := range in {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			out[i] = f(item)
		}()
	}
	wg.Wait()
	return out
}

// discoverConcurrency bounds the fan-out width of each individual fanOut
// call, not the program as a whole — there is no shared bound. Inventory is
// the worst case: localRepos' fan-out and githubList's own fan-out (one gh
// process per resolved owner) can be in flight at the same time, each up to
// discoverConcurrency() wide, alongside the single tea process. Its peak is
// therefore roughly 2*discoverConcurrency()+1 processes, not
// discoverConcurrency()+2. (localRepos runs Discover to completion first, so
// discoverDir's fan-out and localRepos' do not overlap each other.)
// Measured on a 500-repo synthetic fixture (M3 Air, warm cache): serial
// process spawn was the whole cost — 9.1s wall at 93% of a single core end to
// end. gitStatus spawned up to two git processes per repo at the time of that
// measurement (status, then rev-list on a clean tree); it now spawns exactly
// one, whatever the tree's state (forgectl#216). The `remote get-url` spawn
// belongs to localRepos' separate fan-out, not this count.
// Isolating just the fan-out: serial 13.6s → 8 workers 3.5s → 16
// workers 3.2s. The knee sits at NumCPU; 16 buys only 8% over 8. Floored at
// 4 so a low-core machine still gets some overlap; capped at 16 because
// spawning one git process per repo unbounded (500+ concurrent git
// processes) is not something to do to a laptop.
func discoverConcurrency() int {
	return max(4, min(runtime.NumCPU(), 16))
}

// sortProjects orders projects by Name, tie-breaking on Dir when two
// entries share a Name (e.g. github/ownerA/tool and gitea/ownerB/tool).
//
// The tie-break is belt-and-suspenders, not a repair for lost ordering:
// fanOut's distinct-index writes already preserve candidate order (see its
// doc comment), and phase 1's os.ReadDir-driven walk already produces that
// candidate order in Dir-lexicographic order, so in the current pipeline
// the two same-Name entries would already arrive here Dir-sorted even
// without this tie-break. What the tie-break actually buys is independence
// from sort.Slice's own tie-resolution — the standard library explicitly
// does not guarantee it preserves input order for elements the comparator
// treats as equal, so relying on that coincidence would be fragile against
// a future stdlib change or a future caller that feeds this a differently
// ordered input. See TestSortProjects_TieBreaksOnDir, which constructs an
// input directly (bypassing the filesystem walk) to exercise this
// independently of that coincidence.
func sortProjects(projects []Project) {
	sort.Slice(projects, func(i, j int) bool {
		if projects[i].Name != projects[j].Name {
			return projects[i].Name < projects[j].Name
		}
		return projects[i].Dir < projects[j].Dir
	})
}

// Client discovers and opens local project directories.
type Client struct {
	Dir string
	// rootErr is why Dir is empty when New could not resolve the projects
	// root, so discovery and name lookup can say why instead of reporting an
	// empty directory missing.
	rootErr error
	run     exec.Runner

	// gitBin is resolved once when New constructs the client. Every status
	// probe and the pull it authorizes use this same value, so a later PATH
	// change cannot make the check and mutation execute different binaries.
	gitBin    string
	gitPinned bool
	lookPath  func(string) (string, error)

	// githubOwners is the configured [projects].owners list. Empty means the
	// authenticated login on the configured GitHub host, resolved per
	// Inventory call rather than cached — the answer belongs to whoever gh is
	// authenticated as right now.
	githubOwners []string

	// gitHubHost is the deployment's configured GitHub host ([github].host,
	// already validated by githubauth.ResolveHost at the CLI seam). It pins
	// every gh subprocess and anchors canonicalHost's trusted arm. New defaults
	// it to githubauth.DefaultHost; read it through effectiveGitHubHost, never
	// directly, so a struct-literal Client gets the same default.
	gitHubHost string

	// wings is the resolved [[projects.wings]] placement table. The zero value
	// is a valid empty table — every repo falls to the host tree.
	wings WingTable

	// listCache is what CachedInventory reads GitHub through; nil asks
	// GitHub every time (WithListCache).
	listCache *ghcache.Cache
}

// Option configures a Client at construction. Options exist so the GitHub
// owner scope can be injected from config without every existing caller —
// including the tests that build a Client over a fake runner — having to
// thread a value they do not care about.
type Option func(*Client)

// WithGitHubOwners sets the GitHub accounts the inventory enumerates. The
// slice is copied: the caller's config value must not be mutable through the
// Client afterwards. An empty or nil list keeps the default posture, the
// authenticated GitHub.com login.
func WithGitHubOwners(owners []string) Option {
	return func(c *Client) {
		c.githubOwners = append([]string(nil), owners...)
	}
}

// WithGitHubHost sets the deployment's GitHub host. The value must already be
// ResolveHost output — the CLI seam validates before construction, and an
// invalid value that somehow arrived here would fail closed anyway (the
// pinned runner refuses gh for a host that fails validation). An empty value
// keeps the default, github.com.
func WithGitHubHost(host string) Option {
	return func(c *Client) {
		if host != "" {
			c.gitHubHost = host
		}
	}
}

// WithListCache gives CachedInventory its cache. Nothing else reads through it.
func WithListCache(cache *ghcache.Cache) Option {
	return func(c *Client) { c.listCache = cache }
}

// WithWings sets the resolved [[projects.wings]] placement table. The table
// must already be ResolveWings output — the CLI seam validates every name and
// repo entry before construction. An empty table is the default: every repo
// lands in the host tree.
func WithWings(table WingTable) Option {
	return func(c *Client) { c.wings = table }
}

// WingFor returns the wing r is filed into, or "" for the host tree. Exported
// because the CLI's --dry-run and its "already cloned elsewhere" message need
// the same answer Clone will act on, rather than recomputing it.
func (c *Client) WingFor(r Repo) string { return c.wings.For(r.Owner, r.Name) }

// ProjectsDir returns the resolved projects root ($PROJECTS_DIR, else
// ~/Projects). Exported so --dry-run can call Placement without a Client-shaped
// duplicate of the same resolution.
func (c *Client) ProjectsDir() string { return c.Dir }

// GitHubHost returns the deployment's effective GitHub host — the value every
// gh subprocess is pinned to. CLI call sites need it for ParseCloneTarget and
// the non-default-host stderr note.
func (c *Client) GitHubHost() string { return c.effectiveGitHubHost() }

// effectiveGitHubHost is the one place the zero-value fallback lives. A Client
// built by struct literal (tests, and any future caller that skips New)
// carries no host, and every consumer of that field now makes a SECURITY
// decision with it: canonicalHost's trusted arm, and both clone dispatches.
//
// Without this, converting the dispatch from the constant `case "github"` to a
// field comparison would inherit the hole rather than the defense — a
// zero-value client would fail the trusted branch and fall through to cloning
// a server-supplied URL with no GH_HOST pin and no token scrub. canonicalHost
// has defaulted an empty host since the exact-match fix; this makes the same
// defense reachable from the dispatch side.
func (c *Client) effectiveGitHubHost() string {
	if c.gitHubHost == "" {
		return githubauth.DefaultHost
	}
	return c.gitHubHost
}

// WithGitBinary overrides the git executable used by status probes and pulls.
// The path must already be absolute and clean; anything else selects the same
// fail-closed unavailable state as a failed construction-time PATH lookup.
// Production relies on New's own resolution; this explicit seam is primarily
// for deterministic callers and tests that provide their own runner.
func WithGitBinary(path string) Option {
	return func(c *Client) {
		if filepath.IsAbs(path) && filepath.Clean(path) == path {
			c.gitBin = path
		} else {
			c.gitBin = ""
		}
		c.gitPinned = true
	}
}

// withGitLookPath replaces PATH resolution for same-package tests. Unlike an
// explicit binary override, the resolved result still goes through New's
// absolute-path normalization.
func withGitLookPath(fn func(string) (string, error)) Option {
	return func(c *Client) { c.lookPath = fn }
}

// ResolveRoot returns the projects root: $PROJECTS_DIR (a leading ~/ is
// expanded), else ~/Projects. It is what [New] uses, exported so a caller that
// only needs the directory does not build a Client. The home directory is
// looked up only when the answer needs it, so an absolute $PROJECTS_DIR
// resolves even where no home exists; when the lookup is needed and fails it
// returns an error rather than a root relative to the working directory.
func ResolveRoot() (string, error) {
	return resolveRoot(os.UserHomeDir)
}

// resolveRoot is ResolveRoot with the home lookup injected.
func resolveRoot(userHome func() (string, error)) (string, error) {
	dir := os.Getenv("PROJECTS_DIR")
	if dir != "" && !strings.HasPrefix(dir, "~/") {
		return dir, nil
	}
	home, err := userHome()
	if err != nil {
		return "", fmt.Errorf("resolving projects root: %w", err)
	}
	if dir == "" {
		return filepath.Join(home, "Projects"), nil
	}
	return filepath.Join(home, dir[2:]), nil
}

// New builds a Client. It reads $PROJECTS_DIR, falling back to ~/Projects.
// A leading ~ is expanded so env vars stored as "~/Projects" work correctly.
// It also resolves git exactly once to an absolute path; a lookup failure is
// retained as an empty pin so status probes fail closed as StatusUnknown.
func New(run exec.Runner, opts ...Option) *Client {
	return newWithRoot(run, ResolveRoot, opts...)
}

// newWithRoot is New with the root resolution injected.
func newWithRoot(run exec.Runner, resolve func() (string, error), opts ...Option) *Client {
	// A failed root resolution leaves Dir empty and keeps the cause: discovery
	// and name lookup report it, and Placement refuses an empty root, so
	// nothing resolves against the working directory.
	root, rootErr := resolve()
	if rootErr != nil {
		slog.Warn("Failed to resolve projects root.", "error", rootErr)
	}
	c := &Client{Dir: root, rootErr: rootErr, run: run, lookPath: osexec.LookPath, gitHubHost: githubauth.DefaultHost}
	for _, opt := range opts {
		opt(c)
	}
	if !c.gitPinned {
		c.gitPinned = true
		if path, err := c.lookPath(gitenv.Bin); err == nil {
			if abs, err := filepath.Abs(path); err == nil {
				c.gitBin = abs
			}
		}
	}
	return c
}

// gitBinary returns New's pinned answer. An empty result is the fail-closed
// unavailable state: gitStatus reports Unknown and PullAll never mutates.
func (c *Client) gitBinary() string {
	return c.gitBin
}

// Discover returns every project found under Dir, covering both layouts in
// play during the canonical-layout transition:
//
//   - legacy flat clones: Dir/<repo>               (.git at the top level)
//   - canonical clones:   Dir/<host>/<owner>/<repo> (.git three levels down)
//
// A top-level entry is walked as a canonical host bucket only when it
// contains at least one owner/repo path that bottoms out in a git repo;
// otherwise it's treated as a flat project itself, so legacy discovery
// (including non-git dirs, which still get a zero GitStatus) is unchanged.
func (c *Client) Discover(ctx context.Context) ([]Project, error) {
	return c.discoverDir(ctx, c.Dir)
}

// discoverCandidate is a project's identity resolved by the pure-filesystem
// walk phase of discoverDir, deferred so the subprocess-spawning status
// check (discoverProject) can run across every candidate in one bounded
// fan-out instead of serially inline with the walk.
type discoverCandidate struct {
	name string
	dir  string
}

// discoverDir is Discover's dir-parameterized body — PullAll walks a
// caller-supplied subtree (`pull-all [dir]`) the same way Discover walks
// c.Dir, so the two share this implementation rather than diverging.
//
// Discovery runs in two phases: phase 1 is a plain serial filesystem walk
// (ReadDir/Stat only, no subprocesses) that resolves every project's (name,
// dir); phase 2 fans discoverProject's git spawns out across
// discoverConcurrency() workers. Splitting it this way keeps the cheap walk
// serial and simple while parallelizing only the part that's actually slow.
func (c *Client) discoverDir(ctx context.Context, dir string) ([]Project, error) {
	if dir == "" && c.rootErr != nil {
		return nil, termsafe.Error(c.rootErr)
	}
	candidates, err := discoverCandidates(dir)
	if err != nil {
		return nil, err
	}

	projects := fanOut(candidates, func(cand discoverCandidate) Project {
		return c.discoverProject(ctx, cand.name, cand.dir)
	})

	sortProjects(projects)
	return projects, nil
}

// LocalNames returns the name of every project Discover would list under dir,
// sorted and de-duplicated, from discovery's filesystem walk alone: no git
// status probe, no subprocess, no network. It is the hub's argument-picker
// source (forgectl#730), which must open instantly and stay local. A missing
// or unreadable dir yields nil.
func LocalNames(dir string) []string {
	candidates, err := discoverCandidates(dir)
	if err != nil {
		return nil
	}
	seen := make(map[string]bool, len(candidates))
	names := make([]string, 0, len(candidates))
	for _, cand := range candidates {
		if seen[cand.name] {
			continue
		}
		seen[cand.name] = true
		names = append(names, cand.name)
	}
	sort.Strings(names)
	return names
}

// discoverCandidates is discovery's phase 1: the serial filesystem walk that
// resolves every project's (name, dir) without spawning anything.
func discoverCandidates(dir string) ([]discoverCandidate, error) {
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("projects directory not found: %s (set PROJECTS_DIR to the folder that holds your repos, or create it)", termsafe.QuotePath(dir))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("reading projects directory: %w", err)
	}
	var candidates []discoverCandidate
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		top := filepath.Join(dir, e.Name())
		isRepo := isGitRepo(top)

		// The wing pass runs whether or not `top` is itself a checkout: a wing
		// directory can be both, and the cadence-ecosystem wing on this estate
		// IS both. That case is exactly what the old isGitRepo short-circuit
		// hid, and restoring the short-circuit here would re-hide it.
		var found bool
		if wing := discoverWingCandidates(top); len(wing) > 0 {
			candidates = append(candidates, wing...)
			found = true
		}

		// The host pass does NOT run on a checkout, and the asymmetry is
		// load-bearing. A checkout is never a host bucket, so this pass could
		// only match at `<root>/<repo>/<owner>/<name>` — three levels inside a
		// repo, which is where a vendored checkout, a submodule, or a test
		// fixture repo lives. resolve.go's searchRoot names that exact hazard
		// as why it stops at depth 2, and PullAll would run `git pull --rebase`
		// in whatever it found. The wing pass matching one level shallower is
		// the deliberate exception, because that layout is a real one; three
		// levels inside a checkout is not.
		if !isRepo {
			if canon := discoverCanonicalHostCandidates(top); len(canon) > 0 {
				candidates = append(candidates, canon...)
				found = true
			}
		}

		if isRepo {
			candidates = append(candidates, discoverCandidate{e.Name(), top})
			continue
		}
		if found {
			continue
		}
		// Not a repo and holding none — a plain directory is still a project,
		// which is what keeps a scratch notes folder listed.
		candidates = append(candidates, discoverCandidate{e.Name(), top})
	}
	return candidates, nil
}

// isWingMember is THE definition of a wing member, and it is deliberately a
// named predicate rather than an inline isGitRepo call.
//
// Two independent walkers apply this rule — discoverWingCandidates below (for
// `projects list`) and searchRoot in resolve.go (for `surface launch`) — and a
// layout rule implemented twice is exactly the shape that drifts: tighten the
// marker in one and the two commands start disagreeing about what exists on
// disk, with nothing red to show for it. One function, both callers.
//
// The rule is the .git marker, not merely being a directory. That is what
// keeps an OWNER directory — which sits at the same depth and holds repos but
// is not one — from matching.
//
// A submodule is not a member: its .git marker is real, but it belongs to the
// checkout above it, pinned at a commit that checkout records. Listing it as
// its own project let `projects pull-all` rebase it off that commit
// (forgectl#1698). An independent checkout inside a checkout wing — the
// cadence-ecosystem shape, whose members are gitignored, not submodules —
// stays a member.
func isWingMember(dir string) bool {
	return isGitRepo(dir) && !isDeclaredSubmodule(dir)
}

// maxGitmodulesBytes bounds the .gitmodules read. A real one is a few lines
// per submodule; anything larger is not worth parsing to answer one question.
const maxGitmodulesBytes = 1 << 20

// isDeclaredSubmodule reports whether the parent directory's .gitmodules
// declares dir (by its base name) as a submodule path. A missing, unreadable,
// or oversized .gitmodules declares nothing.
func isDeclaredSubmodule(dir string) bool {
	return declaredSubmodules(filepath.Dir(dir))[filepath.Base(dir)]
}

// declaredSubmodules parses parent's .gitmodules once and returns the set of
// cleaned submodule path entries. A missing, unreadable, or oversized
// .gitmodules returns nil.
func declaredSubmodules(parent string) map[string]bool {
	f, err := os.Open(filepath.Join(parent, ".gitmodules")) //nolint:gosec // G304: a file beside a directory under the operator's projects root
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxGitmodulesBytes+1))
	if err != nil || len(data) > maxGitmodulesBytes {
		return nil
	}
	var subs map[string]bool
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || strings.TrimSpace(key) != "path" {
			continue
		}
		cleaned := filepath.Clean(strings.Trim(strings.TrimSpace(value), `"`))
		if cleaned == "" || cleaned == "." {
			continue
		}
		if subs == nil {
			subs = make(map[string]bool)
		}
		subs[cleaned] = true
	}
	return subs
}

// discoverWingCandidates walks a potential wing directory (Dir/<wing>) ONE
// level deep, collecting every child that isWingMember accepts. Returns nil
// when there are none, signalling the caller that this is not a wing.
//
// DISCOVERY IS STRUCTURAL, not config-driven, and that is a deliberate split
// from placement. Gating discovery on the [[projects.wings]] table too would
// have been one mechanism and more explicit — but a wing missing from config
// would then be invisible to `projects list`, converting the defect this fixes
// into a config-drift defect with the identical symptom. Disk state genuinely
// is the authority for "what already lives here"; it is only "where should a
// NEW clone go" that config has to answer.
//
// The match rule is the .git marker, matching discoverCanonicalHostCandidates
// rather than a plain is-a-directory test. Verified against the live estate:
// the seven wings score 4–28 children, while `github.com` and `git.sjo.lol`
// score 0 (their repos sit a level deeper) and every residue directory scores
// 0 — so the two layouts do not overlap.
func discoverWingCandidates(wingDir string) []discoverCandidate {
	entries, err := os.ReadDir(wingDir)
	if err != nil {
		return nil
	}
	var (
		submodules     map[string]bool
		submodulesRead bool
		out            []discoverCandidate
	)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		child := filepath.Join(wingDir, e.Name())
		if !isGitRepo(child) {
			continue
		}
		if !submodulesRead {
			submodules = declaredSubmodules(wingDir)
			submodulesRead = true
		}
		if submodules[e.Name()] {
			continue
		}
		out = append(out, discoverCandidate{e.Name(), child})
	}
	return out
}

// discoverCanonicalHostCandidates walks a potential host bucket (Dir/<host>)
// two levels deep — owner, then repo — collecting the (name, dir) of every
// repo dir with a .git marker. Pure filesystem work, no subprocesses.
// Returns nil when the bucket contains no such repos, signalling the caller
// to fall back to treating the bucket itself as a flat legacy project (e.g. a
// plain non-git directory like a scratch notes folder).
func discoverCanonicalHostCandidates(hostDir string) []discoverCandidate {
	ownerEntries, err := os.ReadDir(hostDir)
	if err != nil {
		return nil
	}
	var out []discoverCandidate
	for _, oe := range ownerEntries {
		if !oe.IsDir() {
			continue
		}
		ownerDir := filepath.Join(hostDir, oe.Name())
		repoEntries, err := os.ReadDir(ownerDir)
		if err != nil {
			continue
		}
		for _, re := range repoEntries {
			if !re.IsDir() {
				continue
			}
			repoDir := filepath.Join(ownerDir, re.Name())
			if !isGitRepo(repoDir) {
				continue
			}
			out = append(out, discoverCandidate{re.Name(), repoDir})
		}
	}
	return out
}

// discoverProject builds a Project for dir. gitStatus stats .git itself and
// returns StatusNotRepo for a miss, so it's always safe to call — no extra
// subprocess is spawned for a non-git dir.
func (c *Client) discoverProject(ctx context.Context, name, dir string) Project {
	return Project{Name: name, Dir: dir, Status: gitStatus(ctx, c.run, c.gitBinary(), dir)}
}

// isGitRepo reports whether dir has a .git marker.
func isGitRepo(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// localRepos walks the local clones under Dir and attributes each by its origin
// remote — host/owner/name parsed from `git remote get-url origin`, never the
// bare directory name. A dir with no git repo or no origin remote becomes a
// local-only Repo (empty Host/Owner) that dedups by path.
func (c *Client) localRepos(ctx context.Context) ([]Repo, error) {
	projs, err := c.Discover(ctx)
	if err != nil {
		return nil, err
	}
	out := fanOut(projs, func(p Project) Repo {
		r := Repo{
			Name:      p.Name,
			Cloned:    true,
			LocalPath: p.Dir,
			Status:    p.Status,
		}
		// A non-repo has no origin of its own — `git -C` walks up to find one,
		// which would misattribute it to an ancestor repo's origin (and then
		// dedup it away). Skip the spawn entirely for that case.
		// A repository git would block on (a FIFO HEAD) is left
		// unattributed at once rather than after the deadline (#1005).
		if p.Status.State != StatusNotRepo && !gitenv.Blocks(p.Dir) {
			// Bounded (#1005): a FIFO HEAD blocks get-url as it does status.
			bctx, cancel := gitenv.Bounded(ctx)
			url, err := gitenv.Run(bctx, c.run, gitenv.Local, "-C", p.Dir, "remote", "get-url", "origin")
			cancel()
			if err == nil {
				url = strings.TrimSpace(url)
				if host, owner, name := parseRemoteURL(url, c.effectiveGitHubHost()); name != "" {
					r.Host, r.Owner, r.Name = host, owner, name
					// SSHURL is contractually an SSH clone URL; an HTTPS origin would
					// mislabel it in the JSON inventory, so only store SSH-form origins,
					// and none that carries a password (inventorySSHURL).
					r.SSHURL = inventorySSHURL(url)
				}
			}
		}
		return r
	})
	return out, nil
}

// ErrNoSourceReadable is Inventory's error when no source answered: the local
// walk, GitHub, and an installed Gitea all failed. An empty list then would
// read as "you have no projects" when nothing was actually searched.
var ErrNoSourceReadable = errors.New("no project source could be read (local, GitHub, Gitea); the notes say why")

// Inventory builds the unified cross-host project list: local clones merged with
// every repo on GitHub and Gitea, deduped by Repo.Key() with the local clone
// winning (it carries LocalPath + Status). The two remote lists are fetched
// concurrently. A host that errors (gh unauthenticated, gitea unreachable)
// contributes no rows and a human-readable note instead of failing the whole
// call — so a partial outage still answers "where's my project?".
//
// Returns (repos, notes, err). err is ErrNoSourceReadable when no source
// answered, and otherwise non-nil only for a catastrophic local failure that
// isn't a missing projects dir; notes carries per-host degradation messages
// for the caller to surface on stderr, and is returned with the error too.
//
// It always asks GitHub, because pick, clone and worktree act on its rows.
func (c *Client) Inventory(ctx context.Context) ([]Repo, []string, error) {
	repos, notes, _, err := c.inventory(ctx, nil, false)
	return repos, notes, err
}

// CachedInventory is Inventory for a caller that only displays the rows: the
// GitHub listing is read through WithListCache's cache, and the Freshness says
// how old it is. Local and Gitea rows are always read now. refresh asks GitHub
// even when the cached listing is fresh. wait is for a caller that cannot show
// the Freshness: a stale listing another process is refetching is waited for,
// and is returned only with a note.
func (c *Client) CachedInventory(ctx context.Context, refresh, wait bool) ([]Repo, []string, ghcache.Freshness, error) {
	cache := c.listCache
	if wait {
		cache = cache.WaitForRefetch()
	}
	return c.inventory(ctx, cache, refresh)
}

func (c *Client) inventory(ctx context.Context, cache *ghcache.Cache, refresh bool) ([]Repo, []string, ghcache.Freshness, error) {
	slog.Debug("Preparing to build inventory.", "projectsDir", c.Dir)
	start := time.Now()
	var notes []string

	// Kick off both remote fetches first so they overlap the local walk below —
	// the per-clone git fan-out is the slow part, so the network calls hide
	// under it rather than adding to it.
	// notes carries a host's own per-owner diagnostics, which survive even when
	// the host also errors overall — an all-owners-failed GitHub run should say
	// WHICH owners failed, not just that the host degraded.
	type hostResult struct {
		host  string
		repos []Repo
		notes []string
		fresh ghcache.Freshness
		err   error
	}
	const remoteHosts = 2
	ch := make(chan hostResult, remoteHosts)
	// These two labels name the SOURCE — which enumerator produced the rows —
	// not the host a row lands on. They stay fixed strings on purpose: they
	// order the notes deterministically below, and a Gitea run's rows can now
	// carry any hostname (or none, if every row was dropped), so there is no
	// single host to label the source with.
	const (
		sourceGitHub = "github"
		sourceGitea  = "gitea"
	)
	go func() {
		r, n, f, e := githubList(ctx, c.run, cache, refresh, c.githubOwners, c.effectiveGitHubHost())
		ch <- hostResult{sourceGitHub, r, n, f, e}
	}()
	go func() {
		r, e := giteaList(ctx, c.run, c.effectiveGitHubHost())
		ch <- hostResult{host: sourceGitea, repos: r, err: e}
	}()

	// readable counts the sources that answered. An empty inventory from
	// sources that all failed is not "you have no projects" (forgectl#1149).
	readable := 0
	local, err := c.localRepos(ctx)
	if err != nil {
		// A missing/unreadable projects dir shouldn't suppress the remote view —
		// degrade to "no local clones" and note it.
		// Deliberately NOT categorical, unlike the host legs below. Those carry
		// a remote's stderr — text a hostile or MITM'd server authors, with no
		// diagnostic worth the risk. This one carries c.Dir and the OS's own
		// errno text, which is the whole answer to "why is my inventory empty",
		// and it is config- and filesystem-material rather than server-chosen.
		slog.Warn("Failed to enumerate local repos.", "projectsDir", c.Dir, "error", err)
		notes = append(notes, fmt.Sprintf("local: %v", err))
		local = nil
	} else {
		readable++
	}

	// Collect first, fold second: the two fetches finish in whatever order the
	// network decides, but the notes a human reads must not reorder run to run.
	fetched := make(map[string]hostResult, remoteHosts)
	for i := 0; i < remoteHosts; i++ {
		res := <-ch
		fetched[res.host] = res
	}
	fresh := fetched[sourceGitHub].fresh
	var remote []Repo
	for _, host := range []string{sourceGitHub, sourceGitea} {
		res := fetched[host]
		notes = append(notes, res.notes...)
		if host == sourceGitea && errors.Is(res.err, osexec.ErrNotFound) {
			// No tea binary means no Gitea source is set up on this machine —
			// the Gitea leg is config-free, so this is its "not configured"
			// state, not a degraded host. It adds no note, so it neither
			// prints on every run nor trips `projects list --strict`.
			slog.Debug("Skipping Gitea: tea is not installed.")
			continue
		}
		if res.err != nil {
			// Categorical note, raw cause to the log only. res.err reaches here
			// straight off a subprocess — gh stderr, or tea's, which is server-
			// supplied text a hostile or MITM'd host controls. These notes are
			// printed to a terminal, so interpolating %v here would hand that
			// server a write channel to the operator's screen.
			slog.Warn("Host degraded.", "host", host, "error", res.err)
			notes = append(notes, fmt.Sprintf("%s: host query failed", host))
			continue
		}
		slog.Debug("Host succeeded.", "host", host, "count", len(res.repos))
		readable++
		remote = append(remote, res.repos...)
	}
	if readable == 0 {
		slog.Warn("Every project source failed.", "notes", len(notes))
		if ctxErr := ctx.Err(); ctxErr != nil {
			// Keep the cancel or deadline visible to errors.Is.
			return nil, notes, fresh, errors.Join(ErrNoSourceReadable, ctxErr)
		}
		return nil, notes, fresh, ErrNoSourceReadable
	}

	seen := make(map[string]bool, len(local))
	out := make([]Repo, 0, len(local)+len(remote))
	for _, r := range local {
		out = append(out, r)
		seen[r.Key()] = true
	}
	for _, r := range remote {
		if seen[r.Key()] {
			continue // already checked out locally
		}
		out = append(out, r)
		seen[r.Key()] = true
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Host != out[j].Host {
			return out[i].Host < out[j].Host
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Owner < out[j].Owner
	})
	slog.Info("Successfully built inventory.", "total", len(out), "local", len(local), "duration", time.Since(start).Round(time.Millisecond))
	return out, notes, fresh, nil
}

// ListOrg returns every GitHub repo owned by org (a user or org login), for
// the bulk-clone path (`projects clone --org`). org comes straight off the
// command line, so it is vetted as a safe path segment before it becomes a
// `gh` argv: the guard rejects a traversal value and a leading '-' that gh's
// cobra parser would read as a flag rather than a positional. githubListOrg
// re-checks it against the owner charset immediately before argv construction
// — the two guards answer different questions (is it a safe path segment; is
// it a plausible owner), and the value is untrusted for both. The result isn't
// merged with local/gitea state — it's a plain listing to feed straight into
// Clone.
func (c *Client) ListOrg(ctx context.Context, org string) ([]Repo, error) {
	if !validPathSegment(org) {
		// org is argv (`projects clone --org`), echoed capped (#562).
		return nil, fmt.Errorf("invalid GitHub org/user name %s", termsafe.QuoteArgMax(org, termsafe.ArgEchoMaxRunes))
	}
	return githubListOrg(ctx, c.run, org, c.effectiveGitHubHost())
}

// Clone checks out a remote Repo where Placement says it belongs — its wing if
// it has one, otherwise the host/owner/name tree — dispatching by host, and
// returns the local destination path. A repo already present at that dest is a
// no-op (returns its path). Clones on the configured GitHub host go through gh
// (credential handling and the host pin); everything else clones the SSH URL
// directly.
//
// New clones always land in the canonical layout — the flat legacy layout is a
// read-side (Discover) affordance only, so existing on-disk clones stay
// findable without new clones perpetuating the collision-prone flat tree.
func (c *Client) Clone(ctx context.Context, r Repo) (string, error) {
	return c.CloneInto(ctx, r, c.WingFor(r))
}

// CloneInto is Clone with the wing supplied by the caller rather than looked
// up — the seam `projects clone --wing <name>` uses to override the configured
// table for one clone. An empty wing means the host tree, NOT "look it up":
// the lookup is Clone's job, so a caller that means "consult the table" calls
// Clone.
func (c *Client) CloneInto(ctx context.Context, r Repo, wing string) (string, error) {
	slog.Debug("Preparing to clone repo.", "host", r.Host, "owner", r.Owner, "name", r.Name, "wing", wing)
	dest, err := Placement(c.Dir, r, wing)
	if err != nil {
		// Categorical: the rejected segments are exactly the untrusted values,
		// and this string reaches a terminal. They are in the debug log above.
		return "", fmt.Errorf("refusing to clone: %w", err)
	}
	// A repo can be filed two ways — its wing, or the host tree — and only one
	// of them is `dest`. Before creating anything, check whether it is ALREADY
	// checked out at the other one. The 2026-08-04 estate reorganization spent
	// real effort resolving duplicate checkouts; this is the cheap way not to
	// mint new ones, and it also keeps adding or removing a wing entry from
	// silently re-cloning every repo the entry moved.
	//
	// The probe is originMatches, not a bare os.Stat, and that distinction is
	// the whole reason it is safe: a stat alone would let any same-named but
	// DIFFERENT repo suppress a legitimate clone. originMatches asks the
	// checkout who it actually is.
	for _, other := range c.otherPlacements(r, dest) {
		// isGitRepo, not a bare Stat: `git -C <dir>` WALKS UP to find a
		// repository, so probing a same-named non-repo directory nested under
		// an ancestor checkout would return that ancestor's origin — and a
		// match there would make Clone skip a legitimate clone and hand back
		// the wrong path. localRepos guards the identical hazard for the same
		// reason.
		if !isGitRepo(other) {
			continue
		}
		if c.originMatches(ctx, other, r) {
			slog.Info("Repo already checked out under another layout; not cloning a duplicate.",
				"existing", other, "wouldHaveBeen", dest)
			return other, nil
		}
	}

	if _, err := os.Stat(dest); err == nil {
		// Something is already at dest. Only treat it as "already cloned" when it
		// really is THIS repo — the canonical layout already separates repos by
		// host/owner, so a mismatch here means dest was populated by hand (or the
		// remote origin changed), not a bare-name collision.
		if c.originMatches(ctx, dest, r) {
			slog.Debug("Repo already cloned, skipping clone.", "dest", dest, "name", r.Name)
			return dest, nil
		}
		// dest is forgectl-composed from already-guarded segments, so it is
		// safe to name; r.Host/Owner/Name are server-supplied and stay out.
		if twin := dotLeafTwin(r.Name); twin != "" && c.originIsTwin(ctx, dest, r, twin) {
			// A mapped leaf can collide with a real repo of that name: an
			// owner may have both ".github" and "dot-github" (#1057). Name both
			// so the operator knows which two repos share the directory. Both
			// passed Placement's charset guard above, so they are safe to print.
			// Only when the checkout really is the twin: a wing leaf has no
			// owner segment, so another owner's ".github" lands there too, and
			// naming this owner's twin would blame a repo that is not there.
			return "", fmt.Errorf("%s already exists but its origin is a different repo — "+
				"%s/%s and %s/%s file under the same directory; clone it elsewhere by hand",
				dest, r.Owner, r.Name, r.Owner, twin)
		}
		return "", fmt.Errorf("%s already exists but its origin is a different repo — "+
			"clone it elsewhere by hand", dest)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", fmt.Errorf("creating canonical clone parent dirs for %s: %w", termsafe.QuotePath(dest), termsafe.Error(err))
	}
	// The dispatch predicate is the HOSTNAME, not a token. Only the configured
	// GitHub host clones through gh, which supplies its own URL under the
	// GH_HOST pin and the non-default-host token scrub that cloneRepo applies
	// internally. Every other host clones the URL the row carried.
	if r.Host == c.effectiveGitHubHost() {
		if err := cloneRepo(ctx, c.run, r.Owner+"/"+r.Name, dest, c.effectiveGitHubHost()); err != nil {
			slog.Error("Failed to clone from GitHub.", "host", r.Host, "repo", r.Owner+"/"+r.Name, "dest", dest, "error", err)
			return "", err
		}
	} else {
		if err := cloneFromGitea(ctx, c.run, r.SSHURL, dest); err != nil {
			slog.Error("Failed to clone from host.", "host", r.Host, "name", r.Name, "dest", dest, "error", err)
			return "", err
		}
	}
	slog.Info("Successfully cloned repo.", "host", r.Host, "name", r.Name, "dest", dest)
	return dest, nil
}

// Placement returns where r is filed under root. It is the single path
// formula, and it implements the estate's two filing rules verbatim:
//
//	wing != ""  ->  <root>/<wing>/<name>
//	otherwise   ->  <root>/<host>/<owner>/<name>
//
// Every segment is lowercased, mirroring Repo.Key() — the filesystem tree is
// the mirror of the dedup identity, so "where is it cloned" and "what is it"
// never disagree.
//
// It promises A PATH, NOT A POLICY. Three callers with incompatible leaf
// semantics use it — Clone writes a checkout there, Worktree writes a .bare
// plus per-branch trees and refuses an existing leaf, the duplicate probe only
// reads — and none of that belongs in a path formula.
//
// TWO TIERS OF SEGMENT GUARD, because the segments carry different risk. The
// host is the only one that can arrive as an arbitrary hostname from a remote
// URL, so it goes through githubauth.ValidHostSegment: an anchored charset
// that rejects ':' (APFS-legal, rendered as '/' in Finder), a leading '.' (a
// tree invisible to ls), control characters and ANSI escapes, homoglyphs, and
// anything over-long. Owner, name, and wing keep validPathSegment's traversal
// and flag-injection guards, which is what they need.
//
// It returns an error rather than falling back, because falling back is how a
// rejected value still ends up on disk under a different name.
//
// ONE RULE IT CANNOT ENFORCE: a wing must also not be named after the
// configured GitHub host, and Placement is not given that host. Both live
// entry points do check it — ResolveWings for the config table, the --wing
// flag at the CLI seam — via ValidateWingName. A future caller of the exported
// CloneInto that skips both would get past this function; say so here rather
// than let the comment imply a checkpoint this function does not have.
func Placement(root string, r Repo, wing string) (string, error) {
	// OWNER AND NAME GO THROUGH validRepoSegment, NOT validPathSegment, and on
	// BOTH branches even though a wing path contains no owner.
	//
	// Two separate reasons, both learned the hard way. The stronger guard,
	// because a listing row is not the only way a repo name reaches this
	// function: ParseCloneTarget's URL branch takes the last two path segments
	// of an operator-supplied URL with no charset check of its own, so
	// `clone https://host/owner/.git` would otherwise land a checkout whose
	// leaf is `.git` — which makes isGitRepo report the PARENT as a repo and
	// hides every sibling from the inventory. That is the exact defect this
	// plan set out to fix, re-armed through a different door.
	//
	// On both branches, because Placement is the last checkpoint before Clone
	// and Worktree dispatch and both build a `gh repo clone <owner>/<name>`
	// argv from these fields. An owner that only the host branch rejected
	// would still reach that argv on the wing path, where a leading '-' is
	// flag injection. Re-homing only the segments the path happens to use is
	// the classic "removal keeps the consumer, drops the control" downgrade.
	if root == "" {
		return "", fmt.Errorf("refusing to place a repo: no projects root")
	}
	// The NAME is the repo's identity and the leaf is where it is filed, and
	// only the leaf has to dodge the layout's own dot-names: a leading '.'
	// maps to "dot-" (#1057), so the org's ".github" repo lands at
	// "dot-github" while gh and git still get the real name.
	name, ok := repoDirLeaf(strings.ToLower(r.Name))
	if !ok {
		return "", fmt.Errorf("refusing to place a repo: unsafe name segment")
	}
	owner := strings.ToLower(r.Owner)
	if !validRepoSegment(owner) {
		return "", fmt.Errorf("refusing to place a repo: unsafe owner segment")
	}
	if wing != "" {
		// The wing segment gets the HOST-tier guard, not validPathSegment's.
		// A wing sits in the same depth-1 namespace as the host trees, so it
		// needs the same charset — and this branch is reachable from the
		// `--wing` flag, which does not go through ResolveWings.
		w := strings.ToLower(wing)
		if !githubauth.ValidHostSegment(w) {
			return "", fmt.Errorf("refusing to place a repo: unsafe wing segment")
		}
		return filepath.Join(root, w, name), nil
	}
	host := strings.ToLower(r.Host)
	if !githubauth.ValidHostSegment(host) {
		return "", fmt.Errorf("refusing to place a repo: unsafe host segment")
	}
	return filepath.Join(root, host, owner, name), nil
}

// validPathSegment rejects a host/owner/name value that would escape or
// collapse the projects dir when joined onto it (empty → the dir itself;
// "/"/".." → traversal), or smuggle a flag into a `gh`/`git` argv (a leading
// "-" would be read as an option, not a positional). Remote hosts never
// produce such values, but the guard keeps a malformed list row, a
// user-supplied clone target (`clone owner/repo`, `clone --org <login>`), or a
// hand-crafted Repo from turning a clone into a path-traversal, a flag
// injection, or a picked path outside the projects tree.
func validPathSegment(s string) bool {
	return s != "" && s != "." && s != ".." &&
		!strings.HasPrefix(s, "-") &&
		!strings.ContainsAny(s, "/\\")
}

// maxRepoSegmentBytes bounds an owner or repo name used as a path segment.
// POSIX NAME_MAX is 255 and resolve.go silently DROPS longer directory names,
// so a row past this is unwritable and would also be invisible to the
// launcher. 100 is GitHub's own limit for both an owner and a repo name.
const maxRepoSegmentBytes = 100

// validRepoSegment vets an owner or repo NAME arriving from a remote listing —
// gh's JSON, tea's TSV — before it is stamped onto a Repo and becomes a
// directory. validPathSegment is not enough here, and the gap is not
// theoretical: it accepts a leading '.', so a repo literally named ".git"
// yields a wing directory that isGitRepo then reports as a repo, hiding every
// member of that wing; ".bare" collides with the worktree layout's object
// store. It also accepts ':' (APFS-legal, rendered as '/' in Finder), control
// characters and ANSI escapes, whitespace, homoglyphs, and any length.
//
// The charset is pr.ValidOwnerRepoPart's — the repo's one anchored owner/repo
// predicate, reused rather than re-spelled — plus the leading-dot and length
// bounds it does not carry. Rows failing this are dropped from the listing
// rather than repaired: a name we cannot file is a row we cannot act on.
func validRepoSegment(s string) bool {
	return validPathSegment(s) &&
		!strings.HasPrefix(s, ".") &&
		len(s) <= maxRepoSegmentBytes &&
		pr.ValidOwnerRepoPart(s)
}

// dotLeafPrefix replaces a repo name's leading '.' in its directory leaf.
const dotLeafPrefix = "dot-"

// validRepoName vets a repo NAME as an identity: the value that goes into a
// `gh repo clone <owner>/<name>` argv and the inventory key. It is
// validRepoSegment without the leading-dot rule, because a leading dot is a
// real GitHub name (an org's ".github" repo, #1057) and is a hazard only as a
// directory. A name of dots alone (".", "..", "...") is still refused: it has
// no leaf to map.
func validRepoName(s string) bool {
	return validPathSegment(s) &&
		strings.Trim(s, ".") != "" &&
		len(s) <= maxRepoSegmentBytes &&
		pr.ValidOwnerRepoPart(s)
}

// repoDirLeaf maps a repo NAME to the directory leaf it is filed under, and
// reports false for a name that cannot be filed. It is THE mapping: Placement
// uses it, so the clone, the worktree layout, and the duplicate probe all
// agree, and searchRoot uses it so `surface launch .github` finds the checkout.
//
// A leading '.' becomes "dot-": ".github" → "dot-github", ".git" → "dot-git",
// ".bare" → "dot-bare". The leaf then takes validRepoSegment's full check, so
// the mapping can never produce a leaf the layout rejects. The inventory needs
// no mapping: it attributes a checkout by its origin remote, which carries
// the real name.
func repoDirLeaf(name string) (string, bool) {
	if !validRepoName(name) {
		return "", false
	}
	leaf := name
	if rest, ok := strings.CutPrefix(name, "."); ok {
		leaf = dotLeafPrefix + rest
	}
	if !validRepoSegment(leaf) {
		return "", false
	}
	return leaf, true
}

// originIsTwin reports whether the checkout at dir is r's twin: the same
// host and owner as r, under the twin name dotLeafTwin gave.
func (c *Client) originIsTwin(ctx context.Context, dir string, r Repo, twin string) bool {
	host, owner, name, ok := c.originOf(ctx, dir)
	return ok && host == r.Host && strings.EqualFold(owner, r.Owner) && strings.EqualFold(name, twin)
}

// dotLeafTwin returns the other repo name that repoDirLeaf files under the
// same leaf as name — "dot-github" for ".github" and the reverse — or "" when
// no other name can share it.
func dotLeafTwin(name string) string {
	if rest, ok := strings.CutPrefix(name, "."); ok {
		return dotLeafPrefix + rest
	}
	if len(name) > len(dotLeafPrefix) && strings.EqualFold(name[:len(dotLeafPrefix)], dotLeafPrefix) {
		return "." + name[len(dotLeafPrefix):]
	}
	return ""
}

// otherPlacements returns every path r could legitimately occupy OTHER than
// dest — the host tree, plus its configured wing.
//
// It returns a slice rather than a single path because there are up to THREE
// candidates, not two: `--wing foo` on a repo the table files under `bar`
// makes `dest` the `foo` path, the host tree one alternative, and `bar` — the
// place the repo most likely actually is — the other. Returning only "the
// other one" would miss exactly the case an override creates, which is when a
// duplicate is most likely.
//
// Unplaceable candidates are dropped rather than erroring: this is a probe, and
// a path that cannot be composed is a path nothing can be checked out at.
func (c *Client) otherPlacements(r Repo, dest string) []string {
	var out []string
	add := func(p string, err error) {
		if err != nil || p == dest {
			return
		}
		for _, seen := range out {
			if seen == p {
				return
			}
		}
		out = append(out, p)
	}
	add(Placement(c.Dir, r, ""))
	if configured := c.WingFor(r); configured != "" {
		add(Placement(c.Dir, r, configured))
	}
	return out
}

// originMatches reports whether the git checkout at dir has an origin remote that
// resolves to r's (host, owner, name) — i.e. dir really is r, not a same-named
// repo from a different host.
func (c *Client) originMatches(ctx context.Context, dir string, r Repo) bool {
	host, owner, name, ok := c.originOf(ctx, dir)
	return ok && host == r.Host && owner == r.Owner && name == r.Name
}

// originOf returns the (host, owner, name) the checkout at dir's origin
// remote parses to, and false when there is none or it cannot be read.
func (c *Client) originOf(ctx context.Context, dir string) (host, owner, name string, ok bool) {
	// Bounded (#1005): dir may be any checkout already at the placement, and
	// a FIFO HEAD there blocks get-url for good; one Blocks sees is refused
	// at once.
	if gitenv.Blocks(dir) {
		return "", "", "", false
	}
	ctx, cancel := gitenv.Bounded(ctx)
	defer cancel()
	url, err := gitenv.Run(ctx, c.run, gitenv.Local, "-C", dir, "remote", "get-url", "origin")
	if err != nil {
		return "", "", "", false
	}
	host, owner, name = parseRemoteURL(strings.TrimSpace(url), c.effectiveGitHubHost())
	return host, owner, name, name != ""
}

// inventorySSHURL returns origin as the SSHURL a local repo records in the
// JSON inventory, or "" (#749). The inventory is written down and printed,
// so an origin such as ssh://user:PASS@host/o/r must not reach it. Only an
// SSH-form origin is kept, and only when it is a redact.Repo shape or holds
// at most one '@' and no "::" and is scp-like git@host:path or an ssh:// URL
// with a host and no password.
// Dropping a password-bearing origin loses no working clone URL: git hands
// ssh the whole "user:PASS@host" as the destination, so ssh logs in as the
// user "user:PASS" and the password is never used as one.
func inventorySSHURL(origin string) string {
	if !isSSHURL(origin) {
		return ""
	}
	if _, ok := redact.Repo(origin); ok {
		return origin
	}
	if strings.Count(origin, "@") > 1 || strings.Contains(origin, "::") {
		return ""
	}
	if !strings.HasPrefix(origin, "ssh://") {
		// scp-like git@host:path: the userinfo is exactly "git".
		return origin
	}
	u, err := neturl.Parse(origin)
	if err != nil || u.Host == "" {
		return ""
	}
	if _, hasPassword := u.User.Password(); hasPassword {
		return ""
	}
	return origin
}

// isSSHURL reports whether a git remote URL uses an SSH transport — the ssh://
// scheme or the scp-like git@host:path form.
func isSSHURL(u string) bool {
	return strings.HasPrefix(u, "ssh://") || strings.HasPrefix(u, "git@")
}
