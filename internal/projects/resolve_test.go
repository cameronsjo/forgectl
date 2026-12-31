package projects

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The resolver decides which directory a session runs in, so every test here
// is really asking the same question: can it be made to pick one the operator
// did not name?

// projectRoot builds a root with both layouts forgectl creates.
func projectRoot(t *testing.T) *Client {
	t.Helper()
	root := t.TempDir()

	mkdir := func(parts ...string) string {
		t.Helper()
		p := filepath.Join(append([]string{root}, parts...)...)
		if err := os.MkdirAll(p, 0o750); err != nil {
			t.Fatal(err)
		}
		return p
	}

	mkdir("flatproject")                            // flat layout
	mkdir("github.com", "cameronsjo", "forgectl")   // host/owner/repo
	mkdir("github.com", "cameronsjo", "cadence")    //
	mkdir("git.example", "someone", "forgectl")     // same repo name, other host
	mkdir("github.com", "cameronsjo", "deep", "no") // too deep to match

	return &Client{Dir: root}
}

// TestResolveTarget_FindsABareNameInEitherLayout is the baseline. Without it
// every refusal below could pass against a resolver that finds nothing.
func TestResolveTarget_FindsABareNameInEitherLayout(t *testing.T) {
	c := projectRoot(t)

	flat, err := c.ResolveTarget("flatproject")
	if err != nil {
		t.Fatalf("a flat project was not found: %v", err)
	}
	if filepath.Base(flat) != "flatproject" {
		t.Errorf("resolved to %q, want the flat project", flat)
	}

	nested, err := c.ResolveTarget("cadence")
	if err != nil {
		t.Fatalf("a host/owner/repo project was not found: %v", err)
	}
	if !strings.HasSuffix(nested, filepath.Join("github.com", "cameronsjo", "cadence")) {
		t.Errorf("resolved to %q, want the nested project", nested)
	}
}

// TestResolveTarget_RefusesAnAmbiguousName is the rule that matters most. Two
// projects share a name across hosts, and picking either would be picking
// which of the operator's repositories to open a session in.
func TestResolveTarget_RefusesAnAmbiguousName(t *testing.T) {
	c := projectRoot(t)

	if _, err := c.ResolveTarget("forgectl"); !errors.Is(err, ErrTargetAmbiguous) {
		t.Errorf("a name matching two projects = %v, want ErrTargetAmbiguous", err)
	}
}

// TestResolveTarget_MatchesExactly keeps prefix and case from being a match.
// A resolver that guessed would run a session somewhere the operator did not
// name, and would look like it worked.
//
// The "CADENCE" row is the one that earns its place. macOS's default
// filesystem is case-insensitive, so a stat-based lookup finds "cadence" when
// asked for "CADENCE" — and FileInfo.Name() reports the spelling that was
// asked for, so nothing downstream notices. This row fails on a Mac against
// any implementation that joins a path and stats it, and passes trivially on
// Linux, which is exactly why it has to be here rather than assumed.
func TestResolveTarget_MatchesExactly(t *testing.T) {
	c := projectRoot(t)

	for _, name := range []string{"caden", "cadence2", "CADENCE", "cadence "} {
		t.Run(name, func(t *testing.T) {
			if _, err := c.ResolveTarget(name); !errors.Is(err, ErrTargetNotFound) {
				t.Errorf("ResolveTarget(%q) = %v, want ErrTargetNotFound", name, err)
			}
		})
	}
}

// TestResolveTarget_DoesNotWalkBelowTheKnownLayouts keeps a vendored checkout
// from being a match. Matching one would start a session inside a dependency.
func TestResolveTarget_DoesNotWalkBelowTheKnownLayouts(t *testing.T) {
	c := projectRoot(t)

	// github.com/cameronsjo/deep/no exists, one level below where the
	// host/owner/repo layout ends.
	if _, err := c.ResolveTarget("no"); !errors.Is(err, ErrTargetNotFound) {
		t.Errorf("a directory below the known layouts = %v, want ErrTargetNotFound", err)
	}
	// The control: its parent, which IS at repo depth, does match.
	if _, err := c.ResolveTarget("deep"); err != nil {
		t.Errorf("a directory at repo depth was not found: %v", err)
	}
}

// TestResolveTarget_DoesNotFollowDirectorySymlinksByName is the redirection
// guard.
//
// A symlink inside the root could otherwise silently send a launch anywhere on
// the filesystem while the operator typed nothing but a project name. Naming
// the target explicitly is the supported way to reach a linked directory, and
// the second half asserts that path still works — otherwise this test would be
// consistent with a resolver that simply refuses symlinks everywhere.
func TestResolveTarget_DoesNotFollowDirectorySymlinksByName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink semantics differ on Windows")
	}
	c := projectRoot(t)

	elsewhere := t.TempDir()
	link := filepath.Join(c.Dir, "linked")
	if err := os.Symlink(elsewhere, link); err != nil {
		t.Fatal(err)
	}

	if _, err := c.ResolveTarget("linked"); !errors.Is(err, ErrTargetNotFound) {
		t.Errorf("a bare name resolved through a directory symlink = %v, want ErrTargetNotFound", err)
	}

	// Named explicitly, it resolves — to the link's target, canonicalized.
	got, err := c.ResolveTarget(link)
	if err != nil {
		t.Fatalf("an explicitly named symlink was refused: %v", err)
	}
	want, err := filepath.EvalSymlinks(elsewhere)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("explicit path resolved to %q, want the canonical target %q", got, want)
	}
}

// TestResolveTarget_TreatsPathsAsLocations covers the other shape. An explicit
// path may be anywhere, including outside the root, because naming it is the
// operator making the choice themselves.
func TestResolveTarget_TreatsPathsAsLocations(t *testing.T) {
	c := projectRoot(t)
	outside := t.TempDir()

	got, err := c.ResolveTarget(outside)
	if err != nil {
		t.Fatalf("an absolute path outside the root was refused: %v", err)
	}
	want, err := filepath.EvalSymlinks(outside)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("resolved to %q, want %q", got, want)
	}

	// A relative path is a location too, and is resolved against the caller's
	// cwd rather than the project root.
	if err := os.Chdir(outside); err != nil {
		t.Skipf("cannot change directory: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(c.Dir) })

	if _, err := c.ResolveTarget("."); err != nil {
		t.Errorf("the current directory was refused: %v", err)
	}
}

// TestResolveTarget_RefusesNonDirectories keeps a file from becoming a working
// directory, where it would fail later and less clearly.
func TestResolveTarget_RefusesNonDirectories(t *testing.T) {
	c := projectRoot(t)

	file := filepath.Join(c.Dir, "afile")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := c.ResolveTarget(file); !errors.Is(err, ErrTargetUnusable) {
		t.Errorf("a regular file as an explicit path = %v, want ErrTargetUnusable", err)
	}
	if _, err := c.ResolveTarget("afile"); !errors.Is(err, ErrTargetNotFound) {
		t.Errorf("a regular file as a bare name = %v, want ErrTargetNotFound", err)
	}
	if _, err := c.ResolveTarget(""); !errors.Is(err, ErrTargetUnusable) {
		t.Errorf("an empty target = %v, want ErrTargetUnusable", err)
	}
}

// TestResolveTarget_RefusesAnUnsearchablyLargeRoot proves the cap binds.
//
// The root is operator-controlled and can be pathological. A resolver that
// called ReadDir(-1) would materialize the whole thing before anything could
// refuse; this asserts the budget is reached and reported rather than paged in.
func TestResolveTarget_RefusesAnUnsearchablyLargeRoot(t *testing.T) {
	root := t.TempDir()
	// One over the budget, so the cap is what stops the walk.
	for i := range maxExaminedEntries + 1 {
		if err := os.Mkdir(filepath.Join(root, "d"+itoa(i)), 0o750); err != nil {
			t.Skipf("cannot create the fixture (filesystem limit?): %v", err)
		}
	}
	c := &Client{Dir: root}

	if _, err := c.ResolveTarget("nothing-here"); !errors.Is(err, ErrSearchTooLarge) {
		t.Errorf("an oversized root = %v, want ErrSearchTooLarge", err)
	}
}

// TestResolveTarget_ErrorsNeverEchoTheName keeps a command-line argument out of
// a terminal-rendered error. It is not secret, but it is attacker-shaped input
// to a message that gets printed.
func TestResolveTarget_ErrorsNeverEchoTheName(t *testing.T) {
	c := projectRoot(t)

	hostile := "\x1b[2Kmissing-project"
	_, err := c.ResolveTarget(hostile)
	if err == nil {
		t.Fatal("a missing project resolved successfully")
	}
	if strings.Contains(err.Error(), hostile) || strings.Contains(err.Error(), "\x1b") {
		t.Errorf("the error echoed the operator's argument: %q", err.Error())
	}
}

// itoa avoids importing strconv for one call in a fixture loop.
func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

// TestResolveTarget_FindsWingMember covers `surface launch <name>` for a wing
// member. searchRoot is an independent second implementation of the layout
// rules, so it has to learn wings separately from Discover — and a wing member
// sits exactly where an owner directory would, so without the pass it is
// walked THROUGH rather than matched.
func TestResolveTarget_FindsWingMember(t *testing.T) {
	tmp := t.TempDir()
	member := filepath.Join(tmp, "cadence-ecosystem", "forgectl")
	if err := os.MkdirAll(filepath.Join(member, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	c := &Client{Dir: tmp}
	got, err := c.ResolveTarget("forgectl")
	if err != nil {
		t.Fatalf("ResolveTarget: %v", err)
	}
	want, _ := filepath.EvalSymlinks(member)
	if got != want {
		t.Errorf("ResolveTarget = %q; want %q", got, want)
	}
}

// TestResolveTarget_WingPassRequiresGitMarker keeps the wing pass from
// swallowing an OWNER directory, which sits at the same depth and holds repos
// but is not one. Without the .git gate, `launch cameronsjo` would resolve to
// the owner directory and start a session in a folder of repos.
func TestResolveTarget_WingPassRequiresGitMarker(t *testing.T) {
	tmp := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmp, "github.com", "cameronsjo", "quickmd", ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Client{Dir: tmp}).ResolveTarget("cameronsjo"); !errors.Is(err, ErrTargetNotFound) {
		t.Errorf("resolving an owner directory = %v; want ErrTargetNotFound", err)
	}
}

// TestResolveTarget_DuplicateCheckoutNamesBothPaths: a repo checked out in
// both a wing and the host tree is a real estate defect, and the refusal has
// to say which two directories to reconcile. A bare count cannot be acted on.
func TestResolveTarget_DuplicateCheckoutNamesBothPaths(t *testing.T) {
	tmp := t.TempDir()
	wing := filepath.Join(tmp, "cadence-ecosystem", "forgectl")
	host := filepath.Join(tmp, "github.com", "cameronsjo", "forgectl")
	for _, d := range []string{wing, host} {
		if err := os.MkdirAll(filepath.Join(d, ".git"), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	_, err := (&Client{Dir: tmp}).ResolveTarget("forgectl")
	if !errors.Is(err, ErrTargetAmbiguous) {
		t.Fatalf("err = %v; want ErrTargetAmbiguous", err)
	}
	for _, want := range []string{"cadence-ecosystem", "github.com"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q; the operator cannot act on a bare count", err, want)
		}
	}
}

// TestResolveTarget_WingsDoNotDeepenTheWalk pins the depth contract wings
// inherit. A wing adds one KNOWN layout at depth 2, not unbounded depth — a
// deeper walk would start matching vendored checkouts and node_modules, and
// launching into a dependency is the failure that contract prevents.
func TestResolveTarget_WingsDoNotDeepenTheWalk(t *testing.T) {
	tmp := t.TempDir()
	deep := filepath.Join(tmp, "wing", "member", "vendor", "buried")
	if err := os.MkdirAll(filepath.Join(deep, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tmp, "wing", "member", ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Client{Dir: tmp}).ResolveTarget("buried"); !errors.Is(err, ErrTargetNotFound) {
		t.Errorf("a repo at depth 4 resolved = %v; want ErrTargetNotFound", err)
	}
}

// TestResolveTarget_DoesNotDescendIntoAWingMember: a wing member is a
// checkout, so its children are that repo's own contents — never repos in a
// host tree. Matching one and then walking into it anyway let `launch
// internal` resolve to <root>/<wing>/<repo>/internal, checked with isRealDir
// alone and with no .git of its own: a session started inside a subdirectory
// of an unrelated repo.
func TestResolveTarget_DoesNotDescendIntoAWingMember(t *testing.T) {
	tmp := t.TempDir()
	member := filepath.Join(tmp, "cadence-ecosystem", "forgectl")
	if err := os.MkdirAll(filepath.Join(member, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	// An ordinary source directory inside that repo — not a project.
	if err := os.MkdirAll(filepath.Join(member, "internal"), 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Client{Dir: tmp}).ResolveTarget("internal"); !errors.Is(err, ErrTargetNotFound) {
		t.Errorf("resolving a wing member's subdirectory = %v; want ErrTargetNotFound", err)
	}
}

func TestExpandHome_ReportsAFailedLookup(t *testing.T) {
	lookupErr := errors.New("no home")
	failing := func() (string, error) { return "", lookupErr }
	for _, p := range []string{"~", "~/x"} {
		got, err := expandHomeWith(p, failing)
		if !errors.Is(err, ErrTargetUnusable) || got != "" {
			t.Errorf("expandHomeWith(%q) = %q, %v; want ErrTargetUnusable and no path", p, got, err)
		}
		if err != nil && !strings.Contains(err.Error(), "no home") {
			t.Errorf("expandHomeWith(%q) error %q lost the cause", p, err)
		}
	}
	// A path with no leading ~ never consults home.
	for _, p := range []string{"/abs/x", "rel/x", "~user/x"} {
		got, err := expandHomeWith(p, failing)
		if err != nil || got != p {
			t.Errorf("expandHomeWith(%q) = %q, %v; want unchanged, nil", p, got, err)
		}
	}
	ok, err := expandHomeWith("~/x", func() (string, error) { return "/h", nil })
	if err != nil || ok != filepath.Join("/h", "x") {
		t.Errorf("expandHomeWith(~/x) = %q, %v", ok, err)
	}
}

// TestResolveTarget_DotNameFindsItsMappedLeaf: `.github` is cloned to a
// `dot-github` leaf (#1057), so launching it by its real name must find that
// checkout, in the host tree and in a wing.
func TestResolveTarget_DotNameFindsItsMappedLeaf(t *testing.T) {
	for _, parts := range [][]string{
		{"github.com", "o", "dot-github"},
		{"wing", "dot-github"},
	} {
		tmp := t.TempDir()
		dir := filepath.Join(append([]string{tmp}, parts...)...)
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o750); err != nil {
			t.Fatal(err)
		}
		got, err := (&Client{Dir: tmp}).ResolveTarget(".github")
		if err != nil {
			t.Fatalf("ResolveTarget(.github) under %v: %v", parts, err)
		}
		if want, _ := filepath.EvalSymlinks(dir); got != want {
			t.Errorf("ResolveTarget(.github) = %q; want %q", got, want)
		}
	}
}

// TestResolveTarget_DoesNotWalkHostBucketsInsideAFlatCheckout: a top-level
// checkout is never a host bucket, so the host pass must not walk
// <root>/<repo>/<owner>/<name>. Without that, `launch config` resolved to
// <root>/myrepo/internal/config, a source directory of an unrelated repo
// (forgectl#1697). discoverCandidates already refuses this pass on a checkout.
func TestResolveTarget_DoesNotWalkHostBucketsInsideAFlatCheckout(t *testing.T) {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "myrepo")
	for _, d := range []string{filepath.Join(repo, ".git"), filepath.Join(repo, "internal", "config")} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := (&Client{Dir: tmp}).ResolveTarget("config"); !errors.Is(err, ErrTargetNotFound) {
		t.Errorf("resolving a subdirectory two levels inside a flat checkout = %v; want ErrTargetNotFound", err)
	}

	// A wing that is itself a checkout keeps its members resolvable.
	member := filepath.Join(repo, "member")
	if err := os.MkdirAll(filepath.Join(member, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	got, err := (&Client{Dir: tmp}).ResolveTarget("member")
	if err != nil {
		t.Fatalf("resolving a member of a checkout wing: %v", err)
	}
	if want, _ := filepath.EvalSymlinks(member); got != want {
		t.Errorf("ResolveTarget = %q; want %q", got, want)
	}
}
