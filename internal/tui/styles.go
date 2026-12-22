// Package tui is the Bubble Tea layer: the hub bare `forgectl` opens, and the
// status cockpit. Screens run no command themselves; they return the choice.
package tui

import (
	"os"
)

// glyphSet is the icon vocabulary. iconGlyphs uses Nerd Font glyphs (the
// configured terminal font); asciiGlyphs is the fallback for NO_COLOR or a
// misconfigured Termius profile (--no-icons).
type glyphSet struct {
	Forge string // header / anvil mark
}

var (
	iconGlyphs  = glyphSet{Forge: "\uf0e7"} // nf-fa-bolt — the forge spark
	asciiGlyphs = glyphSet{Forge: "#"}
)

// pickGlyphs returns the active glyph set, honoring an explicit --no-icons
// preference and NO_COLOR (a no-color terminal almost certainly wants plain
// markers too).
func pickGlyphs(noIcons bool) glyphSet {
	if noIcons || os.Getenv("NO_COLOR") != "" {
		return asciiGlyphs
	}
	return iconGlyphs
}
