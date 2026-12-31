package termsafe

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// IsControlOrInvisible reports whether r is a terminal control, bidi control,
// format character, line/paragraph separator, variation selector, other
// default-ignorable code point, or U+2800 BRAILLE PATTERN BLANK. It is the
// stripping predicate for text that is normalized before display or matching.
func IsControlOrInvisible(r rune) bool {
	return IsUnsafeTerminalRune(r) || IsInvisibleRune(r)
}

// IsControlOrFormat reports whether r is a Cc control, a Cf format character
// (bidi overrides, zero-width runes, the tag block), or a line/paragraph
// separator. Unlike IsControlOrInvisible it admits variation selectors, so a
// validator built on it accepts emoji presentation sequences (U+FE0F) in
// agent-written titles while still refusing every rune that can reorder,
// hide, or break a line.
func IsControlOrFormat(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
}

// ValidSingleLine reports whether s is valid UTF-8 containing no rune that
// IsControlOrFormat reports (no newlines, tabs, bidi overrides, or zero-width
// runes).
func ValidSingleLine(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if IsControlOrFormat(r) {
			return false
		}
	}
	return true
}

// ValidMultiLine is ValidSingleLine that also admits '\n' and '\t'.
func ValidMultiLine(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r == '\n' || r == '\t' {
			continue
		}
		if IsControlOrFormat(r) {
			return false
		}
	}
	return true
}

// StripFormatKeeping removes every rune IsControlOrFormat reports, except '\t'
// and '\n' when keepTab and keepNewline say so.
func StripFormatKeeping(s string, keepTab, keepNewline bool) string {
	return strings.Map(func(r rune) rune {
		if (keepTab && r == '\t') || (keepNewline && r == '\n') || !IsControlOrFormat(r) {
			return r
		}
		return -1
	}, s)
}

// StripControlsExcept removes every rune satisfying IsControlOrInvisible unless
// keep is non-nil and keep(r) returns true.
func StripControlsExcept(s string, keep func(rune) bool) string {
	i := 0
	for i < len(s) && isPlainASCII(s[i]) {
		i++
	}
	if i == len(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	b.WriteString(s[:i])
	for i < len(s) {
		if c := s[i]; isPlainASCII(c) {
			b.WriteByte(c)
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if !IsControlOrInvisible(r) || (keep != nil && keep(r)) {
			b.WriteRune(r)
		}
		i += size
	}
	return b.String()
}

// StripControlsAndInvisibles removes every rune satisfying IsControlOrInvisible,
// optionally preserving '\t' and '\n'.
func StripControlsAndInvisibles(s string, keepTab, keepNewline bool) string {
	return StripControlsExcept(s, func(r rune) bool {
		return (keepTab && r == '\t') || (keepNewline && r == '\n')
	})
}

// CleanLineMax flattens untrusted text into one plain display line: invalid
// UTF-8 is replaced with U+FFFD, controls, bidi overrides and invisible runes
// are dropped, whitespace runs collapse to one space, and when maxRunes > 0 the
// output is cut to maxRunes runes ending in "…".
func CleanLineMax(s string, maxRunes int) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	var b strings.Builder
	space := false
	for _, r := range s {
		switch {
		case r == '\t' || r == '\n' || r == '\r' || r == ' ':
			space = true
			continue
		case IsControlOrInvisible(r):
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	out := b.String()
	if maxRunes > 0 && utf8.RuneCountInString(out) > maxRunes {
		runes := []rune(out)
		if maxRunes == 1 {
			return "…"
		}
		out = strings.TrimRight(string(runes[:maxRunes-1]), " ") + "…"
	}
	return out
}

// StripOSCAndCSI removes 7-bit and 8-bit OSC (ESC ] / U+009D) and CSI
// (ESC [ / U+009B) terminal escape sequences from s.
func StripOSCAndCSI(s string) string {
	return stripCSI(stripOSC(s))
}

// StripANSI removes OSC, CSI, and two-byte Fe/lone ESC sequences from s.
func StripANSI(s string) string {
	return stripBareESC(StripOSCAndCSI(s))
}

func stripOSC(s string) string {
	if !strings.ContainsRune(s, 0x1b) && !strings.ContainsRune(s, 0x9d) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		startLen := 0
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == ']' {
			startLen = 2
		} else if s[i] >= 0x80 {
			if r, size := utf8.DecodeRuneInString(s[i:]); r == 0x9d {
				startLen = size
			}
		}
		if startLen == 0 {
			b.WriteByte(s[i])
			i++
			continue
		}
		j := i + startLen
		for j < len(s) {
			r, size := utf8.DecodeRuneInString(s[j:])
			if r == 0x07 || r == 0x9c {
				j += size
				break
			}
			if r == 0x1b {
				if j+1 < len(s) && s[j+1] == '\\' {
					j += 2
				}
				break
			}
			j += size
		}
		i = j
	}
	return b.String()
}

func stripCSI(s string) string {
	if !strings.ContainsRune(s, 0x1b) && !strings.ContainsRune(s, 0x9b) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		startLen := 0
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			startLen = 2
		} else if s[i] >= 0x80 {
			if r, size := utf8.DecodeRuneInString(s[i:]); r == 0x9b {
				startLen = size
			}
		}
		if startLen == 0 {
			b.WriteByte(s[i])
			i++
			continue
		}
		j := i + startLen
		for j < len(s) && s[j] >= 0x30 && s[j] <= 0x3f {
			j++
		}
		for j < len(s) && s[j] >= 0x20 && s[j] <= 0x2f {
			j++
		}
		if j < len(s) && s[j] >= 0x40 && s[j] <= 0x7e {
			i = j + 1
			continue
		}
		b.WriteString(s[i : i+startLen])
		i += startLen
	}
	return b.String()
}

func stripBareESC(s string) string {
	if strings.IndexByte(s, 0x1b) < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != 0x1b {
			b.WriteByte(s[i])
			i++
			continue
		}
		if i+1 < len(s) && s[i+1] >= 0x40 && s[i+1] <= 0x5f && s[i+1] != '[' {
			i += 2
			continue
		}
		i++
	}
	return b.String()
}
