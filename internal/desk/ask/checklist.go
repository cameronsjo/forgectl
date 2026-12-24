// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package ask

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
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
	checkItemRe = regexp.MustCompile(`^(\s*)(?:[-*+]|\d{1,9}[.)])\s+\[([ xX])\](?:\s+(.*))?$`)
	listItemRe  = regexp.MustCompile(`^\s*(?:[-*+]|\d{1,9}[.)])\s`)
	headingRe   = regexp.MustCompile(`^ {0,3}(#{1,6})(?:\s+(.*?))?(?:\s+#+)?\s*$`)
	fenceRe     = regexp.MustCompile("^\\s*(`{3,}|~{3,})(.*)$")
	mdLinkRe    = regexp.MustCompile(`!?\[([^\]]*)\]\(\s*<?[^\s)>]+>?(?:\s+"[^"]*")?\s*\)`)
)

// stepsCut ends steps that were too long to keep whole.
const stepsCut = "\n\n(cut: the rest is in the source issue)"

// ParseChecklist reads the unchecked items of a markdown checklist. A
// checkbox nested under an unchecked item is one of that item's steps; one
// nested under a ticked item stands alone. Text inside a code fence is never
// an item or a heading. Control and format characters are dropped, since an
// ask refuses them and issue editors leave invisible ones behind.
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
		fence   string // the open code fence's marker, or ""
		lazy    bool   // the last line can continue as a paragraph
		ordinal = map[string]int{}
		keys    []string
	)
	for _, line := range strings.Split(cleanText(src), "\n") {
		line = strings.TrimRight(expandTabs(line), " ")
		indent := len(line) - len(strings.TrimLeft(line, " "))
		nested := cur != nil && indent > cur.indent
		if fence != "" {
			if cur != nil {
				cur.body = append(cur.body, line)
			}
			if m := fenceRe.FindStringSubmatch(line); m != nil && strings.HasPrefix(m[1], fence) && strings.TrimSpace(m[2]) == "" {
				fence = ""
			}
			continue
		}
		if m := fenceRe.FindStringSubmatch(line); m != nil && (m[1][0] == '~' || !strings.Contains(m[2], "`")) {
			fence, lazy = m[1], false
			if nested {
				cur.body = append(cur.body, line)
			} else {
				cur = nil
			}
			continue
		}
		if m := headingRe.FindStringSubmatch(line); m != nil && !nested {
			cur, lazy = nil, false
			level, text := len(m[1]), plainText(m[2])
			for len(stack) > 0 && stack[len(stack)-1].level >= level {
				stack = stack[:len(stack)-1]
			}
			stack = append(stack, section{level, text, headingBucket(text)})
			continue
		}
		if m := checkItemRe.FindStringSubmatch(line); m != nil && !nested {
			cur, lazy = nil, true
			text := strings.TrimSpace(m[3])
			// Every item counts toward its text's ordinal, ticked ones too,
			// so ticking the first of two like items keeps the second's key.
			norm := strings.ToLower(strings.Join(strings.Fields(plainText(text)), " "))
			ordinal[norm]++
			if m[2] != " " {
				out.Checked++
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
			if norm == "" {
				out.Empty++
				continue
			}
			items = append(items, it)
			keys = append(keys, itemKey(norm, ordinal[norm]))
			continue
		}
		if cur == nil {
			continue
		}
		switch {
		case line == "":
			cur.body, lazy = append(cur.body, ""), false
		case nested, lazy && !listItemRe.MatchString(line):
			cur.body, lazy = append(cur.body, line), true
		default:
			cur = nil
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

// plainText is one markdown line without its link targets and emphasis.
func plainText(s string) string {
	s = mdLinkRe.ReplaceAllString(s, "$1")
	s = strings.NewReplacer("**", "", "__", "", "`", "", "~~", "").Replace(s)
	return strings.Join(strings.Fields(s), " ")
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
	linearWorkspaceRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$`)
	linearIssueRe     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{0,15}-[1-9][0-9]{0,8}$`)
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
