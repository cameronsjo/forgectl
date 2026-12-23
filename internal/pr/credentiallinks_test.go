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

	targets, err := credentialLinkTargets(reviewCredentialPaths(""))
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

	targets, err := credentialLinkTargets(reviewCredentialPaths(""))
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
	cases := map[string]struct{ workspace, tmp string }{
		"workspace":      {inside, ""},
		"temp dir":       {plain, inside},
		"shared git dir": {worktree, ""},
	}
	for name, c := range cases {
		if _, err := reviewSandbox(c.workspace, c.tmp, "github.com"); err != nil {
			t.Fatalf("%s: refused without a link: %v", name, err)
		}
	}
	storeLink(t, dots, filepath.Join(home, ".aws"))
	for name, c := range cases {
		if _, err := reviewSandbox(c.workspace, c.tmp, "github.com"); err == nil || !strings.Contains(err.Error(), "a directory the review needs") {
			t.Errorf("%s: error = %v, want a refusal", name, err)
		}
	}
}
