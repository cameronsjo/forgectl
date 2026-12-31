// Package claudeproject holds Claude Code's on-disk project naming. It
// imports nothing from forgectl, so any package may use it, including the
// surface adapters that the backend barrier test keeps away from
// internal/launch.
package claudeproject

import "strings"

// Slug reproduces Claude Code's project-directory encoding: every character
// outside [A-Za-z0-9] becomes '-', so /Users/x/.dotfiles is -Users-x--dotfiles.
//
// Claude Code replaces per UTF-16 code unit, not per character, so a
// character outside the Basic Multilingual Plane (an emoji, stored as a
// surrogate pair) becomes two dashes: /Users/x/😀proj is -Users-x---proj.
func Slug(dir string) string {
	var b strings.Builder
	b.Grow(len(dir))
	for _, r := range dir {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r > 0xFFFF:
			b.WriteString("--")
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}
