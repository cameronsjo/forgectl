// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package tui

import (
	"regexp"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/cameronsjo/forgectl/internal/termsafe"
	"github.com/cameronsjo/forgectl/internal/theme"
)

// An ask's steps are short markdown. `desk ui` drops the marks a reader does
// not need (#1490) and keeps every character that could be part of a command
// or an address: text in backticks or a fence is drawn as written, backticks
// included, so it reads the same without colour, and a link shows its URL.

var (
	stepsHeadingRe = regexp.MustCompile(`^ {0,3}#{1,6} +(.+?)(?: +#+)?$`)
	stepsBulletRe  = regexp.MustCompile(`^( *)[-*+] +`)
	stepsFenceRe   = regexp.MustCompile("^ {0,3}(```+|~~~+)")
	// stepsInlineRe matches, in order of preference, a code span, a link, and
	// bold text whose marks touch the words they wrap.
	stepsInlineRe = regexp.MustCompile("(`+[^`]+`+)" + `|\[([^\[\]]+)\]\((https?://[^\s()]+)\)|\*\*([^\s*](?:[^*]*[^\s*])?)\*\*`)
)

// stepsLines draws an ask's steps wrapped to width.
func stepsLines(s theme.Styles, steps string, width int) []string {
	var out []string
	fence := ""
	for _, raw := range strings.Split(steps, "\n") {
		if m := stepsFenceRe.FindStringSubmatch(raw); m != nil {
			switch {
			case fence == "":
				fence = m[1]
				continue
			case strings.HasPrefix(m[1], fence) && strings.TrimSpace(raw) == m[1]:
				fence = ""
				continue
			}
		}
		if fence != "" {
			out = append(out, wrapSafe(raw, width)...)
			continue
		}
		out = append(out, stepsLine(s, raw, width)...)
	}
	return out
}

// stepsLine draws one line outside a fence. The text is made inert before any
// style is added, so the only escapes in the result are the theme's.
func stepsLine(s theme.Styles, raw string, width int) []string {
	line := termsafe.SafeLineMax(strings.ReplaceAll(raw, "\t", "    "), 4096)
	base := lipgloss.NewStyle()
	if m := stepsHeadingRe.FindStringSubmatch(line); m != nil {
		line, base = m[1], s.Header
	} else {
		line = stepsBulletRe.ReplaceAllString(line, "$1• ")
	}
	var b strings.Builder
	at := 0
	plain := func(t string) {
		if t != "" {
			b.WriteString(base.Render(t))
		}
	}
	for _, m := range stepsInlineRe.FindAllStringSubmatchIndex(line, -1) {
		plain(line[at:m[0]])
		switch {
		case m[2] >= 0:
			b.WriteString(s.Accent.Render(line[m[2]:m[3]]))
		case m[4] >= 0:
			plain(line[m[4]:m[5]] + " (" + line[m[6]:m[7]] + ")")
		default:
			b.WriteString(base.Bold(true).Render(line[m[8]:m[9]]))
		}
		at = m[1]
	}
	plain(line[at:])
	return strings.Split(lipgloss.Wrap(b.String(), width, " "), "\n")
}
