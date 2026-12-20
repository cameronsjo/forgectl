// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build unix

package restore

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/cameronsjo/forgectl/internal/config"
)

// TestCheckCwdCanonicalizesBothSides covers forgectl#1628: on macOS /tmp is
// a symlink into /private, so hc can report a cwd as /private/tmp/... while
// the root (or $HOME) is spelled /tmp/.... Both sides are compared with
// symlinks resolved, and a cwd outside the root is still refused.
func TestCheckCwdCanonicalizesBothSides(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mkdir := func(parts ...string) string {
		p := filepath.Join(append([]string{base}, parts...)...)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	symlink := func(target string, parts ...string) string {
		p := filepath.Join(append([]string{base}, parts...)...)
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// private/tmp is the real tree; tmp -> private/tmp, as on macOS.
	realTmp := mkdir("private", "tmp")
	linkTmp := symlink(realTmp, "tmp")
	realHome := mkdir("private", "tmp", "home")
	realProject := mkdir("private", "tmp", "home", "proj")
	realSibling := mkdir("private", "tmp", "homeother")
	outside := mkdir("elsewhere")
	symlink(outside, "private", "tmp", "home", "escape")
	linkHome := filepath.Join(linkTmp, "home")

	// $HOME spelled through the symlink, and the default root built from it
	// the way `forgectl resume restore` builds it.
	t.Setenv("HOME", linkHome)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	homeRoots, err := config.Config{}.ResumeRestoreRoots(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(homeRoots) != 1 || homeRoots[0] != linkHome {
		t.Fatalf("ResumeRestoreRoots(%q) = %q, want [%q]", home, homeRoots, linkHome)
	}

	for name, tc := range map[string]struct {
		cwd   string
		roots []string
		ok    bool
	}{
		"symlinked HOME root, real cwd":        {realProject, homeRoots, true},
		"symlinked HOME root, real HOME":       {realHome, homeRoots, true},
		"symlinked HOME root, symlinked cwd":   {filepath.Join(linkHome, "proj"), homeRoots, true},
		"real root, cwd spelled via symlink":   {filepath.Join(linkHome, "proj"), []string{realHome}, true},
		"symlinked root, real cwd":             {realProject, []string{linkHome}, true},
		"symlinked root, sibling prefix":       {realSibling, []string{linkHome}, false},
		"symlinked root, cwd outside":          {outside, []string{linkHome}, false},
		"symlinked root, parent of root":       {realTmp, []string{linkHome}, false},
		"symlink inside root escapes it":       {filepath.Join(realHome, "escape"), []string{linkHome}, false},
		"symlink inside root escapes, as seen": {filepath.Join(linkHome, "escape"), []string{linkHome}, false},
		"missing root matches nothing":         {realProject, []string{filepath.Join(base, "missing")}, false},
	} {
		t.Run(name, func(t *testing.T) {
			err := CheckCwd(tc.cwd, tc.roots)
			if (err == nil) != tc.ok {
				t.Fatalf("CheckCwd(%q, %q) = %v, want ok=%v", tc.cwd, tc.roots, err, tc.ok)
			}
			if err != nil && !errors.Is(err, ErrBadCwd) {
				t.Fatalf("CheckCwd(%q) error %v does not wrap ErrBadCwd", tc.cwd, err)
			}
		})
	}
}

// TestCheckCwdRefusesACwdThatVanishesBeforeItResolves: a link inside a root
// whose target (outside it) is removed between the stat and the resolve must
// be refused, not compared as spelled.
func TestCheckCwdRefusesACwdThatVanishesBeforeItResolves(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "home")
	outside := filepath.Join(base, "elsewhere")
	for _, d := range []string{root, outside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	orig := evalSymlinks
	t.Cleanup(func() { evalSymlinks = orig })
	evalSymlinks = func(p string) (string, error) {
		if p == link {
			return "", &fs.PathError{Op: "lstat", Path: outside, Err: fs.ErrNotExist}
		}
		return orig(p)
	}
	if err := CheckCwd(link, []string{root}); !errors.Is(err, ErrBadCwd) {
		t.Fatalf("CheckCwd(%q) = %v, want it refused", link, err)
	}
}

func TestCanonicalFallsBackToCleanWhenMissing(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone", "deeper")
	got, err := canonical(missing)
	if err != nil || got != filepath.Clean(missing) {
		t.Fatalf("canonical(%q) = %q, %v; want the clean path", missing, got, err)
	}
}
