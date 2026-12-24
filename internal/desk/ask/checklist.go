// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package ask

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cameronsjo/forgectl/internal/lazyregexp"
)

// ChecklistItem is one unchecked "- [ ]" item of a checklist.
type ChecklistItem struct {
	// Heading is the nearest heading that names a bucket, or, when none
	// does, the nearest heading of any kind ("" for an item above them all).
	Heading string
	// Bucket is the bucket the heading names, or "" when it names none.
	Bucket Bucket
	// Title is the item's own line as plain text, at most MaxTitle runes.
	Title string
	// Steps is what the item holds beyond its title: its full text when the
	// title dropped any of it, then the lines nested under it.
	Steps string
	// Key identifies the item within its checklist. It is made from the text
	// of the item's own line and nothing else, so items with the same text
	// share a key wherever they sit, and a reworded item is a new one. A
	// change of letter case is a rewording.
	Key string
}

// Checklist is what [ParseChecklist] read.
type Checklist struct {
	// Items are the unchecked items, in order.
	Items []ChecklistItem
	// Checked counts the items already ticked off.
	Checked int
	// Empty counts unchecked items with no text, which cannot be an ask.
	Empty int
}

var (
	checkItemRe = lazyregexp.New(`^(\s*)(?:[-*+]|\d{1,9}[.)])\s+\[([ xX])\](?:\s+(.*))?$`)
	listItemRe  = lazyregexp.New(`^\s*(?:[-*+]|\d{1,9}[.)])\s`)
	headingRe   = lazyregexp.New(`^ {0,3}(#{1,6})(?:\s+(.*?))?(?:\s+#+)?\s*$`)
	// fenceRe is a code fence's line. Group 1 is the list markers it may
	// open after ("1. ```sh").
	fenceRe = lazyregexp.New("^((?:\\s*(?:[-*+]|\\d{1,9}[.)])\\s+(?:\\[[ xX]\\]\\s+)?)*)\\s*(`{3,}|~{3,})(.*)$")
	// commentRe is a line that starts an HTML comment, after any list markers.
	// opensLateComment finds one that opens further along a line.
	commentRe = lazyregexp.New(`^((?:\s*(?:[-*+]|\d{1,9}[.)])\s+)*)\s*<!--`)
	strongRe  = lazyregexp.New(`(^|[^\pL\pN_])__([^_](?:.*?[^_])??)__($|[^\pL\pN_])`)
	// emStarRe and emUnderRe are single emphasis. The marks must sit outside a
	// word and against the text they hold, so "2*3*4" and snake_case stay.
	emStarRe  = lazyregexp.New(`(^|[^\pL\pN*\\])\*([^\s*\\](?:.*?[^\s*\\])??)\*($|[^\pL\pN*])`)
	emUnderRe = lazyregexp.New(`(^|[^\pL\pN_\\])_([^\s_\\](?:.*?[^\s_\\])??)_($|[^\pL\pN_])`)
	// mdLinkRe is an inline link. Group 2 or 3 is its target, in angle
	// brackets or bare; a bare one may hold one level of parentheses.
	mdLinkRe = lazyregexp.New(`!?\[([^\]]*)\]\(\s*(?:<([^\s>]+)>|((?:[^\s()]|\([^\s()]*\))+))(?:\s+"[^"]*")?\s*\)`)
)

// stepsCut ends steps that were too long to keep whole.
const stepsCut = "\n\n(cut: the rest is in the source issue)"

// ParseChecklist reads the unchecked items of a markdown checklist. A
// checkbox nested under an unchecked item is one of that item's steps; one
// nested under a ticked item, or one with no text, stands alone. Text inside a
// code fence or a multi-line HTML comment is never an item or a heading. A
// comment that opens after other text on its line counts only when a later line
// closes it before another opens, and runs to that line whatever list item it
// opened in. Otherwise a stray "<!--" would drop the items after it unreported.
// Control and format characters are dropped, since an ask refuses them and
// issue editors leave invisible ones behind.
func ParseChecklist(src string) Checklist {
	type raw struct {
		text    string
		heading string
		bucket  Bucket
		body    []string
		indent  int
	}
	type section struct {
		level  int
		text   string
		bucket Bucket
	}
	var (
		out     Checklist
		items   []*raw
		stack   []section
		cur     *raw   // the unchecked item lines are being added to
		fence   string // the open code fence's marker, commentEnd in an HTML comment, or ""
		fenceIn int    // the indent of the list item holding the fence or comment, or -1
		lazy    bool   // the last line can continue as a paragraph
		top     = -1   // the indent of the outermost checkbox lines are under, ticked or not, or -1
	)
	lines := strings.Split(cleanText(src), "\n")
	late := -1 // the line that closes a comment opened after other text, or -1
	// One search that reaches the end of the text is the last, so many openers
	// cannot each read the whole of it.
	searched := false
	lateEnd := func(i int) int {
		if searched {
			return -1
		}
		end := lateCommentEnd(lines, i)
		searched = end == len(lines)
		if searched {
			return -1
		}
		return end
	}
	for i, line := range lines {
		line = strings.TrimRight(expandTabs(line), " ")
		indent := len(line) - len(strings.TrimLeft(line, " "))
		nested := cur != nil && indent > cur.indent
		child := top >= 0 && indent > top
		if fence != "" {
			// Like any block, a fence or comment ends with the list item that holds it.
			// A late comment is the exception.
			if late >= 0 || line == "" || indent > fenceIn {
				if cur != nil {
					cur.body = append(cur.body, line)
				}
				if late >= 0 && i < late || !closesFence(line, fence) {
					continue
				}
				_, rest, _ := strings.Cut(line, commentEnd)
				wasLate := late >= 0
				late = -1
				if fence == commentEnd && opensLateComment(rest) {
					late = lateEnd(i)
				}
				if late < 0 {
					fence = ""
				}
				if wasLate {
					lazy = false
				}
				continue
			}
			fence = ""
		}
		isItem := checkItemRe.FindStringSubmatch(line)
		m := openFence(line)
		if m == nil {
			m = openComment(line)
		}
		if m != nil && (nested || isItem == nil) {
			fence, fenceIn, lazy = m[2], -1, false
			switch {
			case m[1] != "":
				fenceIn = indent
			case nested:
				fenceIn = cur.indent
			case child:
				fenceIn = top
			}
			if !child {
				top = -1
			}
			if nested {
				cur.body = append(cur.body, line)
			} else {
				cur = nil
			}
			continue
		}
		// The line itself is still read below: only what follows it is hidden.
		if opensLateComment(line) {
			if late = lateEnd(i); late >= 0 {
				fence = commentEnd
			}
		}
		if m := headingRe.FindStringSubmatch(line); m != nil && !nested {
			cur, lazy = nil, child
			if !child {
				top = -1
			}
			level, text := len(m[1]), plainText(m[2])
			for len(stack) > 0 && stack[len(stack)-1].level >= level {
				stack = stack[:len(stack)-1]
			}
			stack = append(stack, section{level, text, headingBucket(text)})
			continue
		}
		if isItem != nil {
			text := strings.TrimSpace(isItem[3])
			if !child {
				top = indent
			}
			if nested {
				cur.body, lazy = append(cur.body, line), true
				continue
			}
			cur, lazy = nil, true
			if m := openFence(text); m != nil {
				fence, fenceIn, late = m[2], indent, -1
			}
			if isItem[2] != " " {
				out.Checked++
				continue
			}
			if plainText(text) == "" {
				out.Empty++
				continue
			}
			it := &raw{text: text, indent: indent}
			for i := len(stack) - 1; i >= 0; i-- {
				if i == len(stack)-1 {
					it.heading = stack[i].text
				}
				if stack[i].bucket != "" {
					it.heading, it.bucket = stack[i].text, stack[i].bucket
					break
				}
			}
			cur = it
			items = append(items, it)
			continue
		}
		switch {
		case line == "":
			lazy = false
		case nested, lazy && !listItemRe.MatchString(line):
			lazy = true
		default:
			cur, lazy = nil, child
			if !child {
				top = -1
			}
		}
		if cur != nil {
			cur.body = append(cur.body, line)
		}
	}
	for _, r := range items {
		it := ChecklistItem{Heading: r.heading, Bucket: r.bucket, Key: itemKey(r.text)}
		plain := plainText(r.text)
		it.Title = clip(plain, MaxTitle)
		body := dedent(r.body)
		if it.Title != r.text {
			body = strings.Trim(r.text+"\n\n"+body, "\n")
		}
		it.Steps = clipSteps(body)
		out.Items = append(out.Items, it)
	}
	return out
}

// headingBucket is the bucket a heading names: a bucket's label or name,
// alone or followed by something that is not a word ("Now (blocking)",
// "Optional:"). "Coming" also takes "Coming up" and "Coming soon".
func headingBucket(h string) Bucket {
	h = strings.ToLower(strings.TrimLeftFunc(h, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }))
	names := []struct {
		text string
		b    Bucket
	}{{"coming up", BucketComing}, {"coming soon", BucketComing}}
	for _, b := range Buckets {
		names = append(names, struct {
			text string
			b    Bucket
		}{strings.ToLower(b.Label()), b}, struct {
			text string
			b    Bucket
		}{string(b), b})
	}
	for _, n := range names {
		rest, ok := strings.CutPrefix(h, n.text)
		if !ok {
			continue
		}
		if rest == "" {
			return n.b
		}
		r, _ := utf8.DecodeRuneInString(rest)
		next, _ := utf8.DecodeRuneInString(strings.TrimSpace(rest))
		after, _ := utf8.DecodeRuneInString(rest[utf8.RuneLen(r):])
		if strings.ContainsRune("-_/'’", r) && unicode.IsLetter(after) {
			continue // one longer word: "Soon-to-be-removed"
		}
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsLetter(next) {
			return n.b
		}
	}
	return ""
}

// itemKey is the key of an item whose own line is text: a hash of its plain
// text, letter case included, and its link targets, so an item that links
// another page is another item.
func itemKey(text string) string {
	norm := plainText(text)
	for _, at := range mdLinkRe.FindAllStringIndex(text, -1) {
		m := mdLinkRe.FindStringSubmatch(text[at[0]:at[1]])
		norm += "\x00" + m[2] + m[3]
	}
	sum := sha256.Sum256([]byte("forgectl desk checklist item\x00" + norm))
	return hex.EncodeToString(sum[:8])
}

// openFence is fenceRe's match when line opens a code fence, else nil.
func openFence(line string) []string {
	m := fenceRe.FindStringSubmatch(line)
	if m == nil || m[2][0] == '`' && strings.Contains(m[3], "`") {
		return nil // a backtick fence's info string holds no backtick
	}
	return m
}

// commentEnd closes an HTML comment.
const commentEnd = "-->"

// openComment is commentRe's match, with commentEnd as group 2, when line
// opens an HTML comment and does not close it, else nil.
func openComment(line string) []string {
	m := commentRe.FindStringSubmatch(line)
	if m == nil || strings.Contains(line, commentEnd) {
		return nil
	}
	return append(m, commentEnd)
}

// opensLateComment reports whether line opens an HTML comment that it does not
// close, wherever in the line that is. An opener in a code span, or after a
// backslash, is text.
func opensLateComment(line string) bool {
	for i := 0; i < len(line); {
		switch {
		case line[i] == '\\':
			i += 2
		case line[i] == '`':
			run := backticks(line[i:])
			i += run
			// The span ends at the next run of the same length; with none, the
			// backticks are text.
			for j := i; j < len(line); j++ {
				if n := backticks(line[j:]); n == run {
					i = j + n
					break
				} else if n > 0 {
					j += n - 1
				}
			}
		case strings.HasPrefix(line[i:], "<!--"):
			// "<!-->" is a whole comment, so the end may share the opener's dashes.
			end := strings.Index(line[i+2:], commentEnd)
			if end < 0 {
				return true
			}
			i += 2 + end + len(commentEnd)
		default:
			i++
		}
	}
	return false
}

// lateCommentEnd is the line after i that closes a comment left open on line i,
// -1 when another comment opens first, or len(lines) when nothing closes it. An
// arrow inside a code fence closes nothing.
func lateCommentEnd(lines []string, i int) int {
	fence := ""
	for n := i + 1; n < len(lines); n++ {
		line := lines[n]
		if fence != "" {
			if closesFence(line, fence) {
				fence = ""
			}
			continue
		}
		if m := openFence(line); m != nil {
			fence = m[2]
			continue
		}
		before, _, closed := strings.Cut(line, commentEnd)
		if strings.Contains(before, "<!--") {
			return -1
		}
		if closed {
			return n
		}
	}
	return len(lines)
}

// backticks is the length of the run of backticks s starts with.
func backticks(s string) int {
	return len(s) - len(strings.TrimLeft(s, "`"))
}

// closesFence reports whether line closes the fence or comment opened with fence.
func closesFence(line, fence string) bool {
	if fence == commentEnd {
		return strings.Contains(line, commentEnd)
	}
	m := fenceRe.FindStringSubmatch(line)
	return m != nil && m[1] == "" && strings.HasPrefix(m[2], fence) && strings.TrimSpace(m[3]) == ""
}

// plainText is one markdown line without its link targets and emphasis. Text
// in a code span keeps its characters.
func plainText(s string) string {
	parts := strings.Split(mdLinkRe.ReplaceAllString(s, "$1"), "`")
	// A NUL stands in for each code span while emphasis around it is stripped;
	// cleanText left none in the text.
	var text strings.Builder
	var code []string
	for i, p := range parts {
		if i%2 == 1 && i < len(parts)-1 {
			code = append(code, p)
			p = "\x00"
		}
		text.WriteString(p)
	}
	out := strings.NewReplacer("**", "", "~~", "").Replace(text.String())
	// A match takes in the character after it, so "*a* *b*" needs a second pass.
	for range 2 {
		for _, re := range []*lazyregexp.Regexp{strongRe, emStarRe, emUnderRe} {
			out = re.ReplaceAllString(out, "$1$2$3")
		}
	}
	text.Reset()
	for i, p := range strings.Split(out, "\x00") {
		if i > 0 {
			text.WriteString(code[i-1])
		}
		text.WriteString(p)
	}
	return strings.Join(strings.Fields(text.String()), " ")
}

// cleanText is s with \n line ends and no other control or format
// character, tabs aside.
func cleanText(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			return -1
		}
		return r
	}, s)
}

// expandTabs turns the tabs that indent a line into four-column stops.
func expandTabs(line string) string {
	col := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			col++
		case '\t':
			col += 4 - col%4
		default:
			return strings.Repeat(" ", col) + line[i:]
		}
	}
	return ""
}

// dedent joins lines without the indent they share and without blank lines
// at either end.
func dedent(lines []string) string {
	shared := -1
	for _, l := range lines {
		if l == "" {
			continue
		}
		if n := len(l) - len(strings.TrimLeft(l, " ")); shared < 0 || n < shared {
			shared = n
		}
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		if l != "" {
			out[i] = l[shared:]
		}
	}
	return strings.Trim(strings.Join(out, "\n"), "\n")
}

func clipSteps(s string) string {
	if len(s) <= MaxSteps {
		return s
	}
	s = s[:MaxSteps-len(stepsCut)]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + stepsCut
}

var (
	linearWorkspaceRe = lazyregexp.New(`^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$`)
	linearIssueRe     = lazyregexp.New(`^[A-Za-z][A-Za-z0-9]{0,15}-[1-9][0-9]{0,8}$`)
)

// LinearIssue is a Linear issue named by its web address.
type LinearIssue struct {
	// ID is the issue's identifier, such as "ENG-12".
	ID string
	// URL is its address without the title slug, which changes when the
	// issue is renamed.
	URL string
}

// ParseLinearIssue reads https://linear.app/WORKSPACE/issue/ID, with or
// without the title slug, query and fragment Linear adds to it.
func ParseLinearIssue(raw string) (LinearIssue, error) {
	bad := invalid("%q is not a Linear issue address (https://linear.app/WORKSPACE/issue/ID)", clip(raw, 100))
	raw = strings.TrimSpace(raw)
	if !SafeURL(raw) {
		return LinearIssue{}, bad
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "linear.app") {
		return LinearIssue{}, bad
	}
	p := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(p) < 3 || len(p) > 4 || p[1] != "issue" || !linearWorkspaceRe.MatchString(p[0]) || !linearIssueRe.MatchString(p[2]) {
		return LinearIssue{}, bad
	}
	id := strings.ToUpper(p[2])
	return LinearIssue{ID: id, URL: fmt.Sprintf("https://linear.app/%s/issue/%s", strings.ToLower(p[0]), id)}, nil
}

// sourceFragment starts the fragment of an imported ask's source link.
const sourceFragment = "#ask-"

// SourceLink is the link an imported ask carries: it opens the issue, and
// its fragment is the item's key, so the ask itself records which item it
// came from.
func (i LinearIssue) SourceLink(key string) Link {
	return Link{Label: i.ID, URL: i.URL + sourceFragment + key}
}
