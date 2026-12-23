// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package tui

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/lipgloss/v2"

	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// An ask's steps are short markdown an agent wrote, and may hold commands the
// operator copies. `desk ui` renders only bold prose and links (#1490).
// Everything else is drawn as written, fences, bullets, headings and backticks
// included: a dropped mark could be part of a command (a glob, a crontab line,
// a comment), and a dropped line could hide one.

var (
	// stepsFenceRe is a code fence. An opening backtick fence holds no other
	// backtick on its line, or it is inline code.
	stepsFenceRe = regexp.MustCompile("^ {0,3}(```+|~~~+)([^`]*)$")
	// stepsInlineRe matches a code span, a link, or bold text.
	stepsInlineRe = regexp.MustCompile("(`+[^`]+`+)" + `|\[([^\[\]]+)\]\((https?://[^\s()]+)\)|\*\*([^\s*/](?:[^*/]*[^\s*/])?)\*\*`)
)

// stepsLines draws an ask's steps wrapped to width.
func stepsLines(s theme.Styles, steps string, width int) []string {
	var out []string
	fence := ""
	for _, raw := range strings.Split(steps, "\n") {
		m := stepsFenceRe.FindStringSubmatch(raw)
		switch {
		case m != nil && fence == "":
			fence = m[1]
		case m != nil && strings.HasPrefix(m[1], fence) && strings.TrimSpace(m[2]) == "":
			fence = ""
		case fence == "":
			out = append(out, stepsLine(s, raw, width)...)
			continue
		}
		out = append(out, wrapSafe(raw, width)...)
	}
	return out
}

// stepsLine draws one line outside a fence. The text is made inert before any
// style is added, so the only escapes in the result are the theme's.
func stepsLine(s theme.Styles, raw string, width int) []string {
	line := termsafe.SafeLineMax(strings.ReplaceAll(raw, "\t", "    "), 4096)
	var b strings.Builder
	at := 0
	for _, m := range stepsInlineRe.FindAllStringSubmatchIndex(line, -1) {
		b.WriteString(line[at:m[0]])
		switch {
		case m[2] >= 0:
			b.WriteString(s.Accent.Render(line[m[2]:m[3]]))
		case m[4] >= 0:
			b.WriteString(line[m[4]:m[5]] + " (" + line[m[6]:m[7]] + ")")
		case boldStandsAlone(line, m[0], m[1]):
			b.WriteString(lipgloss.NewStyle().Bold(true).Render(line[m[8]:m[9]]))
		default:
			b.WriteString(line[m[0]:m[1]])
		}
		at = m[1]
	}
	b.WriteString(line[at:])
	return strings.Split(lipgloss.Wrap(b.String(), width, " "), "\n")
}

// boldStandsAlone reports whether the bold text at line[from:to] is set off
// as prose: a space or opening bracket before it, and a space or closing
// punctuation after it. Marks that touch anything else, as in 2**8**2 or
// a path, may be part of a command and stay.
func boldStandsAlone(line string, from, to int) bool {
	before, _ := utf8.DecodeLastRuneInString(line[:from])
	after, _ := utf8.DecodeRuneInString(line[to:])
	return (from == 0 || unicode.IsSpace(before) || strings.ContainsRune(`("'`, before)) &&
		(to == len(line) || unicode.IsSpace(after) || strings.ContainsRune(`.,;:!?)"'`, after))
}
