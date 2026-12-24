// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package ask

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"strconv"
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
	// Key identifies the item within its checklist. It is taken from the
	// item's own line, so it survives a move to another section and a change
	// to the lines under it. A reworded item is a new one.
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
	commentRe = lazyregexp.New(`^((?:\s*(?:[-*+]|\d{1,9}[.)])\s+)*)\s*<!--`)
	strongRe  = lazyregexp.New(`(^|[^\pL\pN_])__([^_](?:.*?[^_])?)__($|[^\pL\pN_])`)
	// mdLinkRe is an inline link. Group 2 or 3 is its target, in angle
	// brackets or bare; a bare one may hold one level of parentheses.
	mdLinkRe = lazyregexp.New(`!?\[([^\]]*)\]\(\s*(?:<([^\s>]+)>|((?:[^\s()]|\([^\s()]*\))+))(?:\s+"[^"]*")?\s*\)`)
)

// stepsCut ends steps that were too long to keep whole.
const stepsCut = "\n\n(cut: the rest is in the source issue)"

// ParseChecklist reads the unchecked items of a markdown checklist. A
// checkbox nested under an unchecked item is one of that item's steps; one
// nested under a ticked item, or one with no text, stands alone. Text inside a
// code fence or a multi-line HTML comment is never an item or a heading.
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
		ordinal = map[string]int{}
		keys    []string
	)
	for _, line := range strings.Split(cleanText(src), "\n") {
		line = strings.TrimRight(expandTabs(line), " ")
		indent := len(line) - len(strings.TrimLeft(line, " "))
		nested := cur != nil && indent > cur.indent
		child := top >= 0 && indent > top
		if fence != "" {
			// Like any block, a fence or comment ends with the list item that holds it.
			if line == "" || indent > fenceIn {
				if cur != nil {
					cur.body = append(cur.body, line)
				}
				if closesFence(line, fence) {
					fence = ""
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
			// Every checkbox counts toward its text's ordinal, ticked ones
			// too, so ticking an item leaves the key of a later item with the
			// same text alone. Boxes under another box, ticked or not, count
			// apart, so adding or removing one leaves the outer ones alone.
			text := strings.TrimSpace(isItem[3])
			norm := keyText(text)
			if child {
				norm = "nested\x00" + norm
			} else {
				top = indent
			}
			ordinal[norm]++
			if nested {
				cur.body, lazy = append(cur.body, line), true
				continue
			}
			cur, lazy = nil, true
			if m := openFence(text); m != nil {
				fence, fenceIn = m[2], indent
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
			keys = append(keys, itemKey(norm, ordinal[norm]))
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
	for i, r := range items {
		it := ChecklistItem{Heading: r.heading, Bucket: r.bucket, Key: keys[i]}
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

func itemKey(norm string, n int) string {
	sum := sha256.Sum256([]byte("forgectl desk checklist item\x00" + strconv.Itoa(n) + "\x00" + norm))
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

// closesFence reports whether line closes the fence or comment opened with fence.
func closesFence(line, fence string) bool {
	if fence == commentEnd {
		return strings.Contains(line, commentEnd)
	}
	m := fenceRe.FindStringSubmatch(line)
	return m != nil && m[1] == "" && strings.HasPrefix(m[2], fence) && strings.TrimSpace(m[3]) == ""
}

// keyText is the text an item's key is made from: its plain text with its
// link targets, so an item that links another page is another item.
func keyText(s string) string {
	return strings.ToLower(plainText(mdLinkRe.ReplaceAllString(s, "$1 $2$3")))
}

// plainText is one markdown line without its link targets and emphasis. Text
// in a code span keeps its characters.
func plainText(s string) string {
	parts := strings.Split(mdLinkRe.ReplaceAllString(s, "$1"), "`")
	for i, p := range parts {
		if i%2 == 1 && i < len(parts)-1 {
			continue
		}
		p = strings.NewReplacer("**", "", "~~", "").Replace(p)
		parts[i] = strongRe.ReplaceAllString(p, "$1$2$3")
	}
	return strings.Join(strings.Fields(strings.Join(parts, "")), " ")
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
