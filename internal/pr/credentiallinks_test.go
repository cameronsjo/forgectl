package pr

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// linkedHome points the credential paths at a fresh home and returns it with
// a dotfiles directory beside it, both by their real paths. No relocation
// variable is set.
func linkedHome(t *testing.T) (home, dots string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, dots = filepath.Join(root, "home"), filepath.Join(root, "dots")
	for _, dir := range []string{home, dots} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	origHome, origEnv := credentialHome, credentialEnv
	t.Cleanup(func() { credentialHome, credentialEnv = origHome, origEnv })
	credentialHome = func() (string, error) { return home, nil }
	credentialEnv = func(string) (string, bool) { return "", false }
	return home, dots
}

// storeFile writes a fake secret at path, making its directories.
func storeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not a secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func storeLink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// deniedReads returns the Read deny rules and the sandbox's denyRead entries
// of a PR review and of a local one, by review kind.
func deniedReads(t *testing.T) map[string][2][]string {
	t.Helper()
	remote, err := remoteProfile("github.com", Ref{Owner: "o", Repo: "r", Number: 42})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][2][]string{}
	for host, perms := range map[string]permissions{"github.com": remote, "": mustLocalProfile(t, "/tmp/forgectl-findings-x")} {
		sb, err := reviewSandbox(t.TempDir(), "", host)
		if err != nil {
			t.Fatal(err)
		}
		out["review of host "+fmt.Sprintf("%q", host)] = [2][]string{perms.Deny, sb.Filesystem.DenyRead}
	}
	return out
}

// TestDeniedReads_FollowLinks covers forgectl#1769: the real file or
// directory behind a symlinked store, or behind a link inside a store, is
// denied by both the permission rules and the sandbox.
//
// Mutation that turns it red: drop credentialLinkTargets' result in
// reviewDeniedReads (the rules) or in reviewSandbox (the sandbox), or the
// addLinksIn call (every link inside a store).
func TestDeniedReads_FollowLinks(t *testing.T) {
	home, dots := linkedHome(t)
	at := func(rel string) string { return filepath.Join(dots, rel) }

	storeFile(t, at("aws/credentials"))
	storeLink(t, at("aws"), filepath.Join(home, ".aws"))
	storeFile(t, at("netrc"))
	storeLink(t, "../dots/netrc", filepath.Join(home, ".netrc"))
	// Two hops.
	storeFile(t, at("npmrc-real"))
	storeLink(t, "npmrc-real", at("npmrc-hop"))
	storeLink(t, at("npmrc-hop"), filepath.Join(home, ".npmrc"))
	// A linked parent directory.
	storeFile(t, at("config/rclone/rclone.conf"))
	storeLink(t, at("config"), filepath.Join(home, ".config"))
	// Links inside real stores: a file, a directory, and a link in that one.
	storeFile(t, at("kubeconfig"))
	storeLink(t, at("kubeconfig"), filepath.Join(home, ".kube/config"))
	storeFile(t, at("pass/key.gpg"))
	storeLink(t, at("pass"), filepath.Join(home, ".password-store/work/team"))
	storeFile(t, at("deep/key.gpg"))
	storeLink(t, at("deep"), at("pass/deep"))
	// Moved by a variable.
	storeFile(t, at("keys/real.pem"))
	storeLink(t, "real.pem", at("keys/client.pem"))
	credentialEnv = func(k string) (string, bool) {
		if k == "CLAUDE_CODE_CLIENT_KEY" {
			return at("keys/client.pem"), true
		}
		return "", false
	}

	for kind, got := range deniedReads(t) {
		rules, sandbox := got[0], got[1]
		for path, rule := range map[string]string{
			at("aws"):           "Read(/" + at("aws") + "/**)",
			at("netrc"):         "Read(/" + at("netrc") + ")",
			at("npmrc-real"):    "Read(/" + at("npmrc-real") + ")",
			at("config/rclone"): "Read(/" + at("config/rclone") + "/**)",
			at("kubeconfig"):    "Read(/" + at("kubeconfig") + ")",
			at("pass"):          "Read(/" + at("pass") + "/**)",
			at("deep"):          "Read(/" + at("deep") + "/**)",
			at("keys/real.pem"): "Read(/" + at("keys/real.pem") + ")",
		} {
			if !slices.Contains(rules, rule) {
				t.Errorf("%s: no rule %q", kind, rule)
			}
			if !slices.Contains(sandbox, path) {
				t.Errorf("%s: the sandbox does not deny reads of %q", kind, path)
			}
		}
		// The spellings stay, and nothing beside a target is denied.
		for _, want := range []string{"~/.aws", "~/.netrc", "~/.kube"} {
			if !slices.Contains(sandbox, want) {
				t.Errorf("%s: the sandbox lost %q", kind, want)
			}
		}
		for _, wide := range []string{dots, at("config"), at("keys"), home} {
			if slices.Contains(sandbox, wide) {
				t.Errorf("%s: the sandbox denies all of %q", kind, wide)
			}
		}
	}
}

// Links that lead nowhere readable, back into their own store, or to a device
// add nothing: a deny on /dev/null would break git, whose hooks path the
// review points there. Mutation: drop the ModeDevice test or the pathWithin
// test in addLinksIn.
func TestDeniedReads_SkipLinksThatNeedNoDeny(t *testing.T) {
	home, _ := linkedHome(t)
	storeLink(t, os.DevNull, filepath.Join(home, ".netrc"))
	storeLink(t, filepath.Join(home, "gone"), filepath.Join(home, ".npmrc"))
	storeLink(t, ".pgpass", filepath.Join(home, ".pgpass"))
	storeFile(t, filepath.Join(home, ".kube/real"))
	storeLink(t, "real", filepath.Join(home, ".kube/config"))
	storeLink(t, "..", filepath.Join(home, ".kube/sub/up"))
	storeLink(t, os.DevNull, filepath.Join(home, ".aws/credentials"))
	storeLink(t, "loop", filepath.Join(home, ".aws/loop"))
	storeLink(t, "/nonexistent-forgectl/x", filepath.Join(home, ".aws/dangling"))

	targets, err := credentialLinkTargets(home, reviewCredentialPaths(""))
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 0 {
		t.Errorf("targets = %v, want none", targets)
	}
}

// Two stores that link into each other end, and each is denied once.
func TestDeniedReads_LinkCycleBetweenStores(t *testing.T) {
	home, dots := linkedHome(t)
	storeFile(t, filepath.Join(dots, "a/key"))
	storeFile(t, filepath.Join(dots, "b/key"))
	storeLink(t, filepath.Join(dots, "b"), filepath.Join(dots, "a/b"))
	storeLink(t, filepath.Join(dots, "a"), filepath.Join(dots, "b/a"))
	storeLink(t, filepath.Join(dots, "a"), filepath.Join(home, ".aws"))

	targets, err := credentialLinkTargets(home, reviewCredentialPaths(""))
	if err != nil {
		t.Fatal(err)
	}
	want := []credentialPath{{filepath.Join(dots, "a"), true}, {filepath.Join(dots, "b"), true}}
	if !slices.Equal(targets, want) {
		t.Errorf("targets = %v, want %v", targets, want)
	}
}

// What cannot be denied refuses the review instead of running it with a
// readable store. Mutation: skip instead of returning each error.
func TestDeniedReads_RefuseWhatCannotBeDenied(t *testing.T) {
	refusals := func(t *testing.T, want string) {
		t.Helper()
		_, remoteErr := remoteProfile("github.com", Ref{Owner: "o", Repo: "r", Number: 42})
		_, localErr := localProfile("/tmp/forgectl-findings-x")
		_, sandboxErr := reviewSandbox(t.TempDir(), "", "github.com")
		for name, err := range map[string]error{"remoteProfile": remoteErr, "localProfile": localErr, "reviewSandbox": sandboxErr} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s error = %v, want one saying %q", name, err, want)
			}
		}
	}
	t.Run("pattern character", func(t *testing.T) {
		home, dots := linkedHome(t)
		storeFile(t, filepath.Join(dots, "aws [old]/credentials"))
		storeLink(t, filepath.Join(dots, "aws [old]"), filepath.Join(home, ".aws"))
		refusals(t, "cannot be denied")
	})
	t.Run("too many files", func(t *testing.T) {
		home, _ := linkedHome(t)
		orig := credentialScanMax
		t.Cleanup(func() { credentialScanMax = orig })
		credentialScanMax = 3
		for _, name := range []string{"a", "b", "c", "d"} {
			storeFile(t, filepath.Join(home, ".aws", name))
		}
		refusals(t, "too many to search for links")
	})
	t.Run("too many targets", func(t *testing.T) {
		home, dots := linkedHome(t)
		orig := credentialTargetMax
		t.Cleanup(func() { credentialTargetMax = orig })
		credentialTargetMax = 2
		for _, name := range []string{"a", "b", "c"} {
			storeFile(t, filepath.Join(dots, name))
			storeLink(t, filepath.Join(dots, name), filepath.Join(home, ".password-store", name))
		}
		refusals(t, "more than the sandbox can deny")
	})
	t.Run("no home", func(t *testing.T) {
		linkedHome(t)
		credentialHome = func() (string, error) { return "", errors.New("HOME is not set") }
		refusals(t, "HOME is not set")
	})
}

// A store linked to a directory that holds the workspace, the review's temp
// dir or a worktree's shared git dir refuses the review: denying it would
// break every command, silently. Mutation: drop refuseHeldPaths.
func TestReviewSandbox_RefusesAStoreLinkHoldingTheReview(t *testing.T) {
	home, dots := linkedHome(t)
	elsewhere := t.TempDir()
	mkdir := func(path string) string {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	inside := mkdir(filepath.Join(dots, "review"))
	worktree := mkdir(filepath.Join(elsewhere, "wt"))
	gitDir := mkdir(filepath.Join(dots, "repo/.git"))
	if err := os.WriteFile(filepath.Join(worktree, ".git"), []byte("gitdir: "+gitDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	plain := mkdir(filepath.Join(elsewhere, "ws"))
	viaLink := filepath.Join(elsewhere, "dots-link")
	storeLink(t, dots, viaLink)
	cases := map[string]struct{ workspace, tmp string }{
		"workspace":                {inside, ""},
		"temp dir":                 {plain, inside},
		"shared git dir":           {worktree, ""},
		"workspace through a link": {filepath.Join(viaLink, "review"), ""},
	}
	for name, c := range cases {
		if _, err := reviewSandbox(c.workspace, c.tmp, "github.com"); err != nil {
			t.Fatalf("%s: refused without a link: %v", name, err)
		}
	}
	storeLink(t, dots, filepath.Join(home, ".aws"))
	for name, c := range cases {
		if _, err := reviewSandbox(c.workspace, c.tmp, "github.com"); err == nil || !strings.Contains(err.Error(), "a path the review needs") {
			t.Errorf("%s: error = %v, want a refusal", name, err)
		}
	}
}

// A PR review needs gh's config, its token file and the CA bundles; a local
// one needs its findings dir. A store linked to any of them refuses, and
// neither kind refuses for what only the other needs. Mutation: drop
// ghReadPaths, its hosts.yml entry, or localProfile's findingsDir.
func TestDeniedReads_RefuseAStoreLinkHoldingWhatTheReviewReads(t *testing.T) {
	remote := func() error {
		_, err := remoteProfile("github.com", Ref{Owner: "o", Repo: "r", Number: 42})
		return err
	}
	refused := func(err error) bool { return err != nil && strings.Contains(err.Error(), "a path the review needs") }

	t.Run("gh config dir", func(t *testing.T) {
		home, _ := linkedHome(t)
		storeFile(t, filepath.Join(home, ".config/gh/config.yml"))
		storeLink(t, home, filepath.Join(home, ".aws/home"))
		if err := remote(); !refused(err) {
			t.Errorf("error = %v, want a refusal", err)
		}
	})
	t.Run("gh token file", func(t *testing.T) {
		home, dots := linkedHome(t)
		storeFile(t, filepath.Join(dots, "gh-hosts.yml"))
		storeLink(t, filepath.Join(dots, "gh-hosts.yml"), filepath.Join(home, ".config/gh/hosts.yml"))
		storeLink(t, dots, filepath.Join(home, ".aws"))
		if err := remote(); !refused(err) {
			t.Errorf("error = %v, want a refusal", err)
		}
		if _, err := localProfile("/tmp/forgectl-findings-x"); err != nil {
			t.Errorf("a local review runs no gh, but was refused: %v", err)
		}
	})
	for _, name := range []string{"GH_CONFIG_DIR", "XDG_CONFIG_HOME", "SSL_CERT_FILE"} {
		t.Run(name, func(t *testing.T) {
			home, dots := linkedHome(t)
			moved := filepath.Join(dots, "moved")
			storeFile(t, moved)
			credentialEnv = func(k string) (string, bool) { return moved, k == name }
			storeLink(t, dots, filepath.Join(home, ".aws"))
			if err := remote(); !refused(err) {
				t.Errorf("error = %v, want a refusal", err)
			}
		})
	}
	t.Run("CA bundle", func(t *testing.T) {
		home, dots := linkedHome(t)
		bundle := filepath.Join(dots, "certs/bundle.crt")
		storeFile(t, bundle)
		orig := publicCertBundles
		t.Cleanup(func() { publicCertBundles = orig })
		publicCertBundles = []string{bundle}
		link := filepath.Join(home, ".docker/certs.d/example.invalid/ca.crt")
		storeLink(t, bundle, link)
		targets, err := credentialLinkTargets(home, reviewCredentialPaths("github.com"))
		if err != nil || len(targets) != 0 {
			t.Errorf("a link to a public CA bundle: targets %v, err %v; want neither", targets, err)
		}
		// A folder holding the bundle may hold secrets too.
		storeLink(t, filepath.Join(dots, "certs"), filepath.Join(home, ".aws"))
		if err := remote(); !refused(err) {
			t.Errorf("error = %v, want a refusal", err)
		}
	})
	t.Run("findings dir", func(t *testing.T) {
		home, dots := linkedHome(t)
		storeLink(t, dots, filepath.Join(home, ".aws"))
		if _, err := localProfile(filepath.Join(dots, "findings")); !refused(err) {
			t.Errorf("error = %v, want a refusal", err)
		}
	})
}

// Only a path nobody can follow, and a directory that is gone or closed to
// this user, are skipped; any other failure refuses. Mutation: return nil
// from either function.
func TestDeniedReads_OtherErrorsRefuse(t *testing.T) {
	dir := t.TempDir()
	other := errors.New("input/output error")
	if err := skipUnresolvable(dir, other); !errors.Is(err, other) {
		t.Errorf("skipUnresolvable on a path that exists = %v, want its error", err)
	}
	if err := skipUnresolvable(filepath.Join(dir, "gone"), other); err != nil {
		t.Errorf("skipUnresolvable on a missing path = %v, want nil", err)
	}
	if err := skipUnlistable(dir, other); !errors.Is(err, other) {
		t.Errorf("skipUnlistable = %v, want its error", err)
	}
	if err := skipUnlistable(dir, os.ErrNotExist); err != nil {
		t.Errorf("skipUnlistable on a missing directory = %v, want nil", err)
	}
	// dir can be searched, so links in it work though it was not listed.
	if err := skipUnlistable(dir, os.ErrPermission); !errors.Is(err, os.ErrPermission) {
		t.Errorf("skipUnlistable on a searchable directory = %v, want a refusal", err)
	}
	if err := skipUnlistable(filepath.Join(dir, "closed"), os.ErrPermission); err != nil {
		t.Errorf("skipUnlistable on a directory that cannot be searched = %v, want nil", err)
	}
}

// A dry run reports the refusal instead of printing a plan that cannot run.
// Mutation: drop the reviewDeniedReads call from PrepareLocal.
func TestPrepareLocal_DryRunReportsAnUndeniableStore(t *testing.T) {
	home, dots := linkedHome(t)
	storeFile(t, filepath.Join(dots, "aws [old]/credentials"))
	storeLink(t, filepath.Join(dots, "aws [old]"), filepath.Join(home, ".aws"))
	c := testClient(t, localGitRunner())
	_, err := c.PrepareLocal(t.Context(), t.TempDir(), PrepareLocalOpts{DryRun: true})
	if err == nil || !strings.Contains(err.Error(), "cannot be denied") {
		t.Errorf("error = %v, want the refusal", err)
	}
}

// Prepare reports it too, before it asks gh about the PR. Mutation: drop the
// reviewDeniedReads call from Prepare.
func TestPrepare_ReportsAnUndeniableStoreBeforeAnyCommand(t *testing.T) {
	home, dots := linkedHome(t)
	storeFile(t, filepath.Join(dots, "aws [old]/credentials"))
	storeLink(t, filepath.Join(dots, "aws [old]"), filepath.Join(home, ".aws"))
	fake := localGitRunner()
	c := testClient(t, fake)
	_, err := c.Prepare(t.Context(), Ref{Owner: "o", Repo: "r", Number: 42}, PrepareOpts{DryRun: true})
	if err == nil || !strings.Contains(err.Error(), "cannot be denied") {
		t.Errorf("error = %v, want the refusal", err)
	}
	if len(fake.Calls) != 0 {
		t.Errorf("ran %v before refusing", fake.Calls)
	}
}

// A store directory that can be searched but not listed hides a link that
// still works for the reviewer. Mutation: return nil for every error in
// addLinksIn's walk.
func TestDeniedReads_RefuseAStoreThatCannotBeListed(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can list any directory")
	}
	home, dots := linkedHome(t)
	storeFile(t, filepath.Join(dots, "awscreds"))
	storeLink(t, filepath.Join(dots, "awscreds"), filepath.Join(home, ".aws/credentials"))
	dir := filepath.Join(home, ".aws")
	if err := os.Chmod(dir, 0o300); err != nil { //nolint:gosec // G302: a dir that can be searched but not listed is the case under test
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // G302: a dir needs its search bit to be removed
	if _, err := credentialLinkTargets(home, reviewCredentialPaths("")); err == nil || !strings.Contains(err.Error(), "cannot be listed") {
		t.Errorf("error = %v, want a refusal", err)
	}
}
