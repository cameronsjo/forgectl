package launch

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
)

// TestResolve_SymlinkedMatchApplies pins the fix for forgectl#1042: a project
// match written through a symlink resolves to its target, so it applies both
// through the symlink and at its target instead of falling through to
// [launch.defaults].
func TestResolve_SymlinkedMatchApplies(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "dir")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o750); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	allow := true
	lc := config.LaunchConfig{
		Defaults: config.LaunchDefaults{AllowDanger: new(bool)},
		Projects: []config.LaunchProject{{Match: link, AllowDanger: &allow}},
	}
	for _, cwd := range []string{link, filepath.Join(link, "sub"), dir, filepath.Join(dir, "sub")} {
		p, proj, err := resolveMatched(lc, cwd, os.UserHomeDir)
		if err != nil {
			t.Fatalf("%s: %v", cwd, err)
		}
		if proj == nil || !p.AllowDanger || p.Match != link {
			t.Errorf("%s: the symlinked block did not apply (allow_danger %v, match %q)", cwd, p.AllowDanger, p.Match)
		}
	}
}

// TestResolve_UnresolvableMatchWarns pins the best-effort half: a match path
// that cannot be resolved warns and is matched lexically, rather than falling
// through to [launch.defaults] without a word.
func TestResolve_UnresolvableMatchWarns(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	allow := true
	lc := config.LaunchConfig{
		Defaults: config.LaunchDefaults{AllowDanger: new(bool)},
		Projects: []config.LaunchProject{{Match: filepath.Join(base, "does-not-exist"), AllowDanger: &allow}},
	}
	var buf bytes.Buffer
	orig := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(orig) })

	p, proj, err := resolveMatched(lc, base, os.UserHomeDir)
	if err != nil {
		t.Fatalf("resolveMatched: %v", err)
	}
	if proj != nil || p.AllowDanger || p.Match != "" {
		t.Errorf("unresolvable block applied (allow_danger %v, match %q)", p.AllowDanger, p.Match)
	}
	if !strings.Contains(buf.String(), "cannot be resolved") {
		t.Errorf("no warning for unresolvable match; log = %q", buf.String())
	}
}

// symlinkFixture makes a physical temp base, or skips when symlinks are
// unavailable.
func symlinkFixture(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(base, filepath.Join(base, ".probe")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	// Every fixture assumes base sits outside any git worktree; a $TMPDIR
	// inside one would refuse every symlink the tests expect followed.
	if wt, ok, err := enclosingWorktree(base); err == nil && ok {
		t.Skipf("temp dir %s is inside git worktree %s", base, wt)
	}
	return base
}

func mkdirs(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	orig := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(orig) })
	return &buf
}

// TestResolve_SymlinkAboveRepoMatches pins the half of forgectl#1042 that
// stays: a symlink outside every git worktree (a moved ~/src) is followed,
// even when the directory it leads to holds repositories.
func TestResolve_SymlinkAboveRepoMatches(t *testing.T) {
	base := symlinkFixture(t)
	realSrc := filepath.Join(base, "volume", "src")
	repo := filepath.Join(realSrc, "foo")
	mkdirs(t, filepath.Join(repo, ".git"), filepath.Join(repo, "sub"))
	src := filepath.Join(base, "src")
	symlink(t, realSrc, src)

	allow := true
	match := filepath.Join(src, "foo")
	lc := config.LaunchConfig{
		Defaults: config.LaunchDefaults{AllowDanger: new(bool)},
		Projects: []config.LaunchProject{{Match: match, AllowDanger: &allow}},
	}
	buf := captureSlog(t)
	for _, cwd := range []string{match, filepath.Join(match, "sub"), repo, filepath.Join(repo, "sub")} {
		p, proj, err := resolveMatched(lc, cwd, os.UserHomeDir)
		if err != nil {
			t.Fatalf("%s: %v", cwd, err)
		}
		if proj == nil || !p.AllowDanger || p.Match != match {
			t.Errorf("%s: the block written through ~/src did not apply (allow_danger %v, match %q)", cwd, p.AllowDanger, p.Match)
		}
	}
	if buf.Len() != 0 {
		t.Errorf("a symlink outside any worktree warned: %q", buf.String())
	}
}

// TestResolve_RepoSymlinkDoesNotWiden pins Cameron's choice on forgectl#1042
// (attack shape 1 in the 2026-10-14 comment): a symlink a repository can
// commit, such as `scratch -> ..`, is not followed, so a block written for
// `<repo>/scratch` with allow_danger does not widen to the whole repo. The
// warning names the symlink. A linked worktree's .git file counts as a
// worktree, as does a repo reached through an outside symlink.
func TestResolve_RepoSymlinkDoesNotWiden(t *testing.T) {
	cases := []struct {
		name    string
		gitFile bool
		viaLink bool
	}{
		{name: "clone"},
		{name: "linked worktree", gitFile: true},
		{name: "repo under a moved src", viaLink: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := symlinkFixture(t)
			repo := filepath.Join(base, "src", "foo")
			mkdirs(t, filepath.Join(repo, "sub"))
			if tc.gitFile {
				if err := os.WriteFile(filepath.Join(repo, ".git"), []byte("gitdir: /elsewhere\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			} else {
				mkdirs(t, filepath.Join(repo, ".git"))
			}
			symlink(t, "..", filepath.Join(repo, "scratch"))
			spelledRepo := repo
			if tc.viaLink {
				symlink(t, filepath.Join(base, "src"), filepath.Join(base, "moved"))
				spelledRepo = filepath.Join(base, "moved", "foo")
			}

			allow := true
			match := filepath.Join(spelledRepo, "scratch")
			lc := config.LaunchConfig{
				Defaults: config.LaunchDefaults{AllowDanger: new(bool)},
				Projects: []config.LaunchProject{{Match: match, AllowDanger: &allow}},
			}
			buf := captureSlog(t)
			for _, cwd := range []string{repo, filepath.Join(repo, "sub"), match} {
				p, proj, err := resolveMatched(lc, cwd, os.UserHomeDir)
				if err != nil {
					t.Fatalf("%s: %v", cwd, err)
				}
				if proj != nil || p.AllowDanger || p.Match != "" {
					t.Errorf("%s: the in-repo symlink widened the block (allow_danger %v, match %q)", cwd, p.AllowDanger, p.Match)
				}
			}
			logged := buf.String()
			for _, want := range []string{
				"symlink inside a git worktree",
				"the block does not apply",
				filepath.Join(repo, "scratch"),
			} {
				if !strings.Contains(logged, want) {
					t.Errorf("warning lacks %q; log = %q", want, logged)
				}
			}
		})
	}
}

// TestResolve_RepoSymlinkWarnsOnlyWhereTheBlockWouldApply pins forgectl#1571
// item 3: a refused in-repo symlink warns only on a launch the followed
// block would have covered, not on every launch from anywhere.
func TestResolve_RepoSymlinkWarnsOnlyWhereTheBlockWouldApply(t *testing.T) {
	base := symlinkFixture(t)
	repo := filepath.Join(base, "src", "foo")
	other := filepath.Join(base, "elsewhere")
	mkdirs(t, filepath.Join(repo, ".git"), other)
	symlink(t, "..", filepath.Join(repo, "scratch"))
	lc := config.LaunchConfig{Projects: []config.LaunchProject{{Match: filepath.Join(repo, "scratch")}}}

	buf := captureSlog(t)
	if _, proj, err := resolveMatched(lc, other, os.UserHomeDir); err != nil || proj != nil {
		t.Fatalf("resolve from %s = %v, %v; want no block", other, proj, err)
	}
	if logged := buf.String(); strings.Contains(logged, "symlink inside a git worktree") {
		t.Errorf("a launch the block could never cover warned: %q", logged)
	}
	if _, proj, err := resolveMatched(lc, repo, os.UserHomeDir); err != nil || proj != nil {
		t.Fatalf("resolve from %s = %v, %v; want no block", repo, proj, err)
	}
	if logged := buf.String(); !strings.Contains(logged, "symlink inside a git worktree") {
		t.Errorf("a launch the followed block would cover did not warn: %q", logged)
	}
}

// TestResolve_RepoSymlinkToRootWarnsOnlyAtRoot pins the root edge of
// forgectl#1571 item 3: a block matching "/" applies only in "/" itself, so a
// refused link to it is quiet everywhere else.
func TestResolve_RepoSymlinkToRootWarnsOnlyAtRoot(t *testing.T) {
	base := symlinkFixture(t)
	repo := filepath.Join(base, "src", "foo")
	mkdirs(t, filepath.Join(repo, ".git"))
	root := string(filepath.Separator)
	symlink(t, root, filepath.Join(repo, "scratch"))
	lc := config.LaunchConfig{Projects: []config.LaunchProject{{Match: filepath.Join(repo, "scratch")}}}

	buf := captureSlog(t)
	if _, proj, err := resolveMatched(lc, repo, os.UserHomeDir); err != nil || proj != nil {
		t.Fatalf("resolve from %s = %v, %v; want no block", repo, proj, err)
	}
	if logged := buf.String(); strings.Contains(logged, "symlink inside a git worktree") {
		t.Errorf("a refused link to the root warned below it: %q", logged)
	}
	if _, proj, err := resolveMatched(lc, root, os.UserHomeDir); err != nil || proj != nil {
		t.Fatalf("resolve from %s = %v, %v; want no block", root, proj, err)
	}
	if logged := buf.String(); !strings.Contains(logged, "symlink inside a git worktree") {
		t.Errorf("a refused link to the root did not warn at the root: %q", logged)
	}
}

// TestResolve_FailedWorktreeCheckWarnsOnlyWhereTheBlockWouldApply pins the
// other branch of forgectl#1571 item 3: when the worktree check itself fails,
// the refusal warns only on a launch the followed block would have covered.
func TestResolve_FailedWorktreeCheckWarnsOnlyWhereTheBlockWouldApply(t *testing.T) {
	base := symlinkFixture(t)
	dir := filepath.Join(base, "src", "foo")
	other := filepath.Join(base, "elsewhere")
	mkdirs(t, dir, other)
	symlink(t, "..", filepath.Join(dir, "scratch"))
	orig := findWorktree
	findWorktree = func(string) (string, bool, error) { return "", false, errors.New("probe failed") }
	t.Cleanup(func() { findWorktree = orig })
	lc := config.LaunchConfig{Projects: []config.LaunchProject{{Match: filepath.Join(dir, "scratch")}}}

	const warning = "may be inside a git worktree"
	buf := captureSlog(t)
	if _, proj, err := resolveMatched(lc, other, os.UserHomeDir); err != nil || proj != nil {
		t.Fatalf("resolve from %s = %v, %v; want no block", other, proj, err)
	}
	if logged := buf.String(); strings.Contains(logged, warning) {
		t.Errorf("a launch the block could never cover warned: %q", logged)
	}
	if _, proj, err := resolveMatched(lc, dir, os.UserHomeDir); err != nil || proj != nil {
		t.Fatalf("resolve from %s = %v, %v; want no block", dir, proj, err)
	}
	if logged := buf.String(); !strings.Contains(logged, warning) {
		t.Errorf("a launch the followed block would cover did not warn: %q", logged)
	}
}

// TestResolve_RepoSymlinkCannotChooseBlockThroughCWD pins the cwd side
// (attack shape 2): the cwd is matched physically, so a repo under a loose
// block that commits `prod -> <strict dir>` gets the strict dir's posture when
// a session starts through the link, not the loose block's.
func TestResolve_RepoSymlinkCannotChooseBlockThroughCWD(t *testing.T) {
	base := symlinkFixture(t)
	sandbox := filepath.Join(base, "sandbox")
	repo := filepath.Join(sandbox, "repo")
	srv := filepath.Join(base, "srv")
	mkdirs(t, filepath.Join(repo, ".git"), srv)
	symlink(t, srv, filepath.Join(repo, "prod"))

	allow := true
	strict := false
	cwd := filepath.Join(repo, "prod")
	for _, tc := range []struct {
		name      string
		projects  []config.LaunchProject
		wantMatch string
	}{
		{name: "defaults", projects: []config.LaunchProject{{Match: sandbox, AllowDanger: &allow}}},
		{name: "strict block", projects: []config.LaunchProject{
			{Match: sandbox, AllowDanger: &allow},
			{Match: srv, AllowDanger: &strict},
		}, wantMatch: srv},
	} {
		lc := config.LaunchConfig{Defaults: config.LaunchDefaults{AllowDanger: new(bool)}, Projects: tc.projects}
		p, _, err := resolveMatched(lc, cwd, os.UserHomeDir)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if p.AllowDanger || p.Match != tc.wantMatch {
			t.Errorf("%s: cwd through the repo link got allow_danger %v, match %q; want false, %q", tc.name, p.AllowDanger, p.Match, tc.wantMatch)
		}
	}
}

// TestResolveMatchPath_ResolvesLikeTheKernel checks the component walk
// outside any worktree, including a ".." that must apply after the symlink
// before it, as the kernel does: with sub -> a/b, `up -> sub/..` is a, not the
// lexical base; and a chain of links through it.
func TestResolveMatchPath_ResolvesLikeTheKernel(t *testing.T) {
	base := symlinkFixture(t)
	mkdirs(t, filepath.Join(base, "a", "b", "c"))
	symlink(t, filepath.Join("a", "b"), filepath.Join(base, "sub"))
	symlink(t, "sub"+string(filepath.Separator)+"..", filepath.Join(base, "up")) // not Join: it would clean to "."
	symlink(t, filepath.Join(base, "up"), filepath.Join(base, "chain"))
	abc := filepath.Join(base, "a", "b", "c")
	for p, want := range map[string]string{
		abc:                                    abc,
		filepath.Join(base, "sub", "c"):        abc,
		filepath.Join(base, "up"):              filepath.Join(base, "a"),
		filepath.Join(base, "chain", "b", "c"): abc,
	} {
		got, err := resolveMatchPath(p)
		if err != nil || got != want {
			t.Errorf("resolveMatchPath(%q) = %q, %v; want %q", p, got, err, want)
			continue
		}
		// The kernel agrees: the path and the answer are the same directory.
		pi, err1 := os.Stat(p)
		wi, err2 := os.Stat(want)
		if err1 != nil || err2 != nil || !os.SameFile(pi, wi) {
			t.Errorf("%q and %q are not the same directory (%v, %v)", p, want, err1, err2)
		}
	}
}

// TestResolveMatchPath_LoopErrors keeps a symlink loop from hanging: it is an
// unresolvable match, matched lexically with the usual warning.
func TestResolveMatchPath_LoopErrors(t *testing.T) {
	base := symlinkFixture(t)
	symlink(t, filepath.Join(base, "l2"), filepath.Join(base, "l1"))
	symlink(t, filepath.Join(base, "l1"), filepath.Join(base, "l2"))
	if _, err := resolveMatchPath(filepath.Join(base, "l1")); err == nil {
		t.Fatal("a symlink loop resolved")
	}
	buf := captureSlog(t)
	if got, ok := physicalMatch(filepath.Join(base, "l1"), base); !ok || got != filepath.Join(base, "l1") {
		t.Errorf("physicalMatch(loop) = %q, %v; want the path, true", got, ok)
	}
	if !strings.Contains(buf.String(), "cannot be resolved") {
		t.Errorf("no warning for a symlink loop; log = %q", buf.String())
	}
}

// TestResolve_RelativeMatchWarns pins forgectl#1700: a relative match such as
// `Projects/foo` is compared against the absolute cwd and never matches. A
// block that tightens posture would then silently never apply, so the launch
// warns, naming the match.
func TestResolve_RelativeMatchWarns(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	lc := config.LaunchConfig{
		Projects: []config.LaunchProject{{Match: "Projects/foo", Model: "sonnet"}},
	}
	var buf bytes.Buffer
	orig := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(orig) })

	if _, proj, err := resolveMatched(lc, base, os.UserHomeDir); err != nil || proj != nil {
		t.Fatalf("resolveMatched = %v, %v; want no match and no error", proj, err)
	}
	if !strings.Contains(buf.String(), "relative") || !strings.Contains(buf.String(), "Projects/foo") {
		t.Errorf("no warning naming the relative match; log = %q", buf.String())
	}
}

// TestRelativeMatches lists exactly the matches that can never prefix an
// absolute cwd: not absolute and not ~-relative. `~user` is not expanded, so
// it is relative too.
func TestRelativeMatches(t *testing.T) {
	lc := config.LaunchConfig{Projects: []config.LaunchProject{
		{Match: "/abs/path"}, {Match: "~"}, {Match: "~/work"},
		{Match: ""}, {Match: "Projects/foo"}, {Match: "~other/x"}, {Match: "./here"},
	}}
	got := RelativeMatches(lc)
	want := []string{"Projects/foo", "~other/x", "./here"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("RelativeMatches = %q; want %q", got, want)
	}
}

// TestRefusedMatches lists exactly what Resolve warns about, without warning:
// only blocks that would cover the cwd, in config order, with the match as
// configured.
func TestRefusedMatches(t *testing.T) {
	base := symlinkFixture(t)
	repo := filepath.Join(base, "repo")
	mkdirs(t, filepath.Join(repo, ".git"), filepath.Join(base, "real"), filepath.Join(base, "other"))
	symlink(t, "..", filepath.Join(repo, "up"))
	symlink(t, filepath.Join(base, "real"), filepath.Join(base, "outside"))
	t.Setenv("HOME", base)
	lc := config.LaunchConfig{Projects: []config.LaunchProject{
		{Match: ""},
		{Match: "relative/path"},
		{Match: filepath.Join(base, "missing")},
		{Match: filepath.Join(base, "outside")},
		{Match: "~/repo/up"},
		{Match: filepath.Join(repo, "up", "real")},
	}}

	buf := captureSlog(t)
	got, err := RefusedMatches(lc, filepath.Join(base, "other"))
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(repo, "up")
	if len(got) != 1 || got[0] != (RefusedMatch{Match: "~/repo/up", Symlink: link, Worktree: repo}) {
		t.Errorf("RefusedMatches = %+v, want only ~/repo/up", got)
	}
	if got, _ := RefusedMatches(lc, filepath.Join(base, "real")); len(got) != 2 {
		t.Errorf("RefusedMatches in real = %+v, want both refused blocks", got)
	}
	if buf.Len() != 0 {
		t.Errorf("RefusedMatches logged: %q", buf.String())
	}

	orig := findWorktree
	probe := errors.New("probe failed")
	findWorktree = func(string) (string, bool, error) { return "", false, probe }
	t.Cleanup(func() { findWorktree = orig })
	if got, _ := RefusedMatches(lc, filepath.Join(base, "other")); len(got) != 1 || !errors.Is(got[0].Err, probe) || got[0].Worktree != "" {
		t.Errorf("RefusedMatches with a failing check = %+v, want the error and no worktree", got)
	}
}

// TestMatchProject_MemoizesSharedPrefixLstats proves that resolving 30 project
// blocks under a shared directory hierarchy probes each shared ancestor once
// rather than N times.
func TestMatchProject_MemoizesSharedPrefixLstats(t *testing.T) {
	base := symlinkFixture(t)
	shared := filepath.Join(base, "workspace", "projects", "wing")
	projects := make([]config.LaunchProject, 30)
	var targetDir string
	for i := range projects {
		dir := filepath.Join(shared, fmt.Sprintf("repo-%02d", i))
		mkdirs(t, dir)
		projects[i] = config.LaunchProject{Match: dir, Model: fmt.Sprintf("model-%02d", i)}
		if i == 17 {
			targetDir = dir
		}
	}
	lc := config.LaunchConfig{Projects: projects}

	lstats := 0
	resolver := newMatchPathResolverWith(func(p string) (fs.FileInfo, error) {
		lstats++
		return os.Lstat(p)
	})
	win := matchProject(lc, filepath.Join(targetDir, "sub"), base, resolver.physicalMatch)
	if win == nil || win.Model != "model-17" {
		t.Fatalf("matchProject winner = %+v, want model-17", win)
	}
	// Shared ancestors of `shared` are Lstat'ed once each (~7 components on
	// macOS temp dirs) plus 30 leaf repo dirs (~37 total), well below the
	// unmemoized ~210+ Lstats (7+ * 30).
	baseDepth := len(splitPath(strings.TrimPrefix(shared, filepath.VolumeName(shared))))
	maxExpected := baseDepth + len(projects)
	if lstats > maxExpected {
		t.Errorf("Lstat count across 30 projects = %d, want <= %d (shared prefixes memoized)", lstats, maxExpected)
	}
}
