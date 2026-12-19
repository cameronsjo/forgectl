// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package restore

import (
	"errors"
	"fmt"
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

// CheckCwdShape is the part of the cwd check that reads nothing: an absolute,
// filepath.Clean-stable path of printable UTF-8 under one of roots. A "~" is
// never expanded, so a path starting with one is not absolute.
func CheckCwdShape(p string, roots []string) error {
	switch {
	case p == "":
		return fmt.Errorf("%w: no cwd recorded", ErrBadCwd)
	case !utf8.ValidString(p) || !printableText(p):
		return fmt.Errorf("%w: it holds a control character or invalid UTF-8", ErrBadCwd)
	case !filepath.IsAbs(p):
		return fmt.Errorf("%w: it is not an absolute path", ErrBadCwd)
	case filepath.Clean(p) != p:
		return fmt.Errorf("%w: it is not a clean path", ErrBadCwd)
	case !underAny(p, roots):
		return fmt.Errorf("%w: it is outside resume.restore_roots", ErrBadCwd)
	}
	return nil
}

// underAny reports whether p is one of roots or inside one. Roots are clean
// absolute paths (config validates them).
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

// CheckCwd is CheckCwdShape plus the filesystem: the path is an existing
// directory owned by the current user, and with symlinks resolved it is
// still under one of roots (also resolved).
func CheckCwd(p string, roots []string) error {
	if err := CheckCwdShape(p, roots); err != nil {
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
	resolvedPath, err := filepath.EvalSymlinks(p)
	if err != nil {
		return fmt.Errorf("%w: its symlinks do not resolve", ErrBadCwd)
	}
	resolved := make([]string, 0, len(roots))
	for _, r := range roots {
		if rr, err := filepath.EvalSymlinks(r); err == nil {
			resolved = append(resolved, rr)
		}
	}
	if !underAny(resolvedPath, resolved) {
		return fmt.Errorf("%w: a symlink takes it outside resume.restore_roots", ErrBadCwd)
	}
	return nil
}
