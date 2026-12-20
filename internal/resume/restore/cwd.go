// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package restore

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// maxNameRunes bounds a space or tab name taken from a "where" label.
const maxNameRunes = 128

// cleanName returns a display name from label text, or "" when it holds
// anything a terminal could act on or is a bare number (herdr's name for an
// unnamed tab).
func cleanName(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || utf8.RuneCountInString(s) > maxNameRunes || !printableText(s) {
		return ""
	}
	if strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' }) < 0 {
		return ""
	}
	return s
}

func printableText(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || termsafe.IsUnsafeTerminalRune(r) {
			return false
		}
	}
	return true
}

// ErrBadCwd reports a recorded cwd a restore will not start a harness in.
var ErrBadCwd = errors.New("cwd refused")

// checkPathShape is the part of the cwd check that reads nothing: the
// recorded string is absolute, filepath.Clean-stable, printable UTF-8. A "~"
// is never expanded, so a path starting with one is not absolute. Roots are
// not compared here: CheckCwd compares canonical forms, so a root or cwd
// spelled through a symlink still matches (forgectl#1628).
func checkPathShape(p string) error {
	switch {
	case p == "":
		return fmt.Errorf("%w: no cwd recorded", ErrBadCwd)
	case !utf8.ValidString(p) || !printableText(p):
		return fmt.Errorf("%w: it holds a control character or invalid UTF-8", ErrBadCwd)
	case !filepath.IsAbs(p):
		return fmt.Errorf("%w: it is not an absolute path", ErrBadCwd)
	case filepath.Clean(p) != p:
		return fmt.Errorf("%w: it is not a clean path", ErrBadCwd)
	}
	return nil
}

// underAny reports whether p is one of roots or inside one. Roots are clean
// absolute paths (config validates them). The prefix check is separator
// aware: /Users/xy is not under /Users/x.
func underAny(p string, roots []string) bool {
	for _, r := range roots {
		if r == "" || !filepath.IsAbs(r) {
			continue
		}
		if r == "/" || p == r || strings.HasPrefix(p, r+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// evalSymlinks is filepath.EvalSymlinks; a test swaps it to make a path
// vanish between CheckCwd's stat and its resolve.
var evalSymlinks = filepath.EvalSymlinks

// canonical returns p with every symlink resolved, or filepath.Clean(p) when
// p does not exist. Any other error (a loop, a permission denied) is
// returned.
func canonical(p string) (string, error) {
	r, err := evalSymlinks(p)
	if err == nil {
		return r, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return filepath.Clean(p), nil
	}
	return "", err
}

// canonicalRoots canonicalizes each root. A root that cannot be resolved for
// any reason but being missing is dropped, so it matches nothing.
func canonicalRoots(roots []string) []string {
	out := make([]string, 0, len(roots))
	for _, r := range roots {
		if r == "" || !filepath.IsAbs(r) {
			continue
		}
		if c, err := canonical(r); err == nil {
			out = append(out, c)
		}
	}
	return out
}

// CheckCwd is checkPathShape plus the filesystem: the path is an existing
// directory owned by the current user, and its canonical form (symlinks
// resolved) is under the canonical form of one of roots. Both sides are
// canonicalized, so a root spelled through a symlink (macOS /tmp is
// /private/tmp) accepts a cwd recorded in either spelling, while a symlink
// inside a root that points out of it is still refused (forgectl#1628).
//
// The cwd must resolve: unlike a root, a cwd that vanishes between the stat
// and the resolve is refused, not compared as spelled, so a link inside a
// root whose target outside it was just removed cannot pass.
//
// Known gap: the check approves the resolved folder, but Apply opens the
// recorded spelling. A cwd recorded through a link outside every root that
// resolves inside one passes, and if that link is repointed between the
// check and the launch, the session starts where it now points. The same
// window already exists for a link inside a root. Closing it means opening
// the resolved path and keeping the spelling for display and for the Claude
// Code cwd comparison (forgectl#1741).
func CheckCwd(p string, roots []string) error {
	if err := checkPathShape(p); err != nil {
		return err
	}
	fi, err := os.Stat(p)
	if err != nil {
		return fmt.Errorf("%w: it does not exist", ErrBadCwd)
	}
	if !fi.IsDir() {
		return fmt.Errorf("%w: it is not a directory", ErrBadCwd)
	}
	if !ownedByMe(fi) {
		return fmt.Errorf("%w: another user owns it", ErrBadCwd)
	}
	resolvedPath, err := evalSymlinks(p)
	if err != nil {
		return fmt.Errorf("%w: its symlinks do not resolve", ErrBadCwd)
	}
	if underAny(resolvedPath, canonicalRoots(roots)) {
		return nil
	}
	if underAny(p, roots) {
		return fmt.Errorf("%w: a symlink takes it outside resume.restore_roots", ErrBadCwd)
	}
	return fmt.Errorf("%w: it is outside resume.restore_roots", ErrBadCwd)
}
