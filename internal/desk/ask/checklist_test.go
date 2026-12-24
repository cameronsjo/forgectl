// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package ask

import (
	"strings"
	"testing"
)

const checklistDoc = `Intro text.

- [ ] Above every heading

## Now

- [ ] Rotate the **deploy** key in [settings](https://example.com/keys)
  1. Open settings
  2. - [ ] a nested box is a step

  Then paste it.
- [x] Already done
  - [ ] Still open under a ticked item
* [ ] Plain star item

### Accounts

- [ ] Inherits the bucket above

## When you have 10 minutes:

1. [ ] Numbered item
` + "```" + `
- [ ] inside a fence
## Optional
` + "```" + `

## Optional

- [X] Ticked with a capital
- [ ] Nice to have

## Coming up

- [ ] Later

## Acceptance criteria

- [ ] Not an ask
- [ ]
`

func TestParseChecklist(t *testing.T) {
	got := ParseChecklist(checklistDoc)
	want := []struct {
		title, heading string
		bucket         Bucket
	}{
		{"Above every heading", "", ""},
		{"Rotate the deploy key in settings", "Now", BucketNow},
		{"Still open under a ticked item", "Now", BucketNow},
		{"Plain star item", "Now", BucketNow},
		{"Inherits the bucket above", "Now", BucketNow},
		{"Numbered item", "When you have 10 minutes:", BucketSoon},
		{"Nice to have", "Optional", BucketOptional},
		{"Later", "Coming up", BucketComing},
		{"Not an ask", "Acceptance criteria", ""},
	}
	if len(got.Items) != len(want) {
		t.Fatalf("got %d items, want %d: %+v", len(got.Items), len(want), got.Items)
	}
	for i, w := range want {
		if it := got.Items[i]; it.Title != w.title || it.Heading != w.heading || it.Bucket != w.bucket {
			t.Errorf("item %d = %q under %q in %q, want %q under %q in %q", i, it.Title, it.Heading, it.Bucket, w.title, w.heading, w.bucket)
		}
	}
	if got.Checked != 2 || got.Empty != 1 {
		t.Errorf("checked=%d empty=%d, want 2 and 1", got.Checked, got.Empty)
	}
	steps := "Rotate the **deploy** key in [settings](https://example.com/keys)\n\n1. Open settings\n2. - [ ] a nested box is a step\n\nThen paste it."
	if got.Items[1].Steps != steps {
		t.Errorf("steps = %q, want %q", got.Items[1].Steps, steps)
	}
	if s := got.Items[3].Steps; s != "" {
		t.Errorf("an item that is only its title needs no steps, got %q", s)
	}
}

// An item's key comes from its text alone.
func TestParseChecklist_KeyIsTheText(t *testing.T) {
	keys := func(doc, title string) []string {
		t.Helper()
		var ks []string
		for _, it := range ParseChecklist(doc).Items {
			if it.Title == title {
				ks = append(ks, it.Key)
			}
		}
		if len(ks) == 0 {
			t.Fatalf("no %q in %q", title, doc)
		}
		return ks
	}
	base := keys("## Now\n- [ ] Sign in\n", "Sign in")[0]
	for name, tc := range map[string]struct {
		doc string
		n   int
	}{
		"moved to another bucket":      {"## Optional\n- [ ] Other\n- [ ] Sign in\n", 1},
		"new steps":                    {"## Now\n- [ ] Sign in\n  - see the page\n", 1},
		"respaced":                     {"## Now\n* [ ]  Sign   in  \n", 1},
		"emphasized":                   {"- [ ] *Sign* in\n", 1},
		"repeated":                     {"- [ ] Sign in\n- [ ] Sign in\n", 2},
		"repeated across buckets":      {"## Now\n- [ ] Sign in\n## Coming\n- [ ] Sign in\n", 2},
		"after a ticked repeat":        {"- [x] Sign in\n- [ ] Sign in\n", 1},
		"after a nested repeat":        {"- [ ] P\n  - [ ] Sign in\n- [ ] Sign in\n", 1},
		"the nested repeat's P ticked": {"- [x] P\n  - [ ] Sign in\n- [ ] Sign in\n", 2},
	} {
		got := keys(tc.doc, "Sign in")
		if len(got) != tc.n {
			t.Errorf("%s: %d items, want %d", name, len(got), tc.n)
		}
		for _, k := range got {
			if k != base {
				t.Errorf("%s: key changed", name)
			}
		}
	}
	if keys("## Now\n- [ ] Sign in now\n", "Sign in now")[0] == base {
		t.Error("a reworded item kept its key")
	}
	if keys("- [ ] Sign In\n", "Sign In")[0] == base {
		t.Error("an item whose letter case changed kept its key")
	}
	link := func(target string) string { return keys("- [ ] See [PR]("+target+")\n", "See PR")[0] }
	if link("<https://x.test/1>") != link("https://x.test/1") {
		t.Error("angle brackets around a link target changed the key")
	}
	for _, two := range [][2]string{
		{"https://x.test/1", "https://x.test/2"},
		{"https://x.test/a_(1)", "https://x.test/a_(2)"},
		{"https://x.test/_a_/", "https://x.test/a/"},
	} {
		if link(two[0]) == link(two[1]) {
			t.Errorf("links to %s and %s share a key", two[0], two[1])
		}
	}
}

// Whatever the text holds, every item must be one the store accepts.
func TestParseChecklist_ItemsAreValidAsks(t *testing.T) {
	doc := "## Now\r\n" +
		"- [ ] zero\u200bwidth \u202ebidi \x1b[2J esc\r\n" +
		"\t- tab nested\r\n" +
		"- [ ] " + strings.Repeat("é", 500) + "\n" +
		"- [ ] long steps\n  " + strings.Repeat("ü", MaxSteps) + "\n"
	items := ParseChecklist(doc).Items
	if len(items) != 3 {
		t.Fatalf("got %d items, want 3", len(items))
	}
	for _, it := range items {
		if _, err := Normalize(Ask{Title: it.Title, Steps: it.Steps, Bucket: BucketNow}); err != nil {
			t.Errorf("item %.40q is refused: %v", it.Title, err)
		}
	}
	if items[0].Title != "zerowidth bidi [2J esc" || items[0].Steps != "- tab nested" {
		t.Errorf("item 0 = %q / %q", items[0].Title, items[0].Steps)
	}
	if !strings.HasPrefix(items[1].Steps, strings.Repeat("é", 500)) {
		t.Error("a cut title's full text is not in the steps")
	}
	if !strings.HasSuffix(items[2].Steps, stepsCut) {
		t.Error("cut steps do not say so")
	}
}

func TestParseChecklist_Structure(t *testing.T) {
	for name, tc := range map[string]struct{ doc, want string }{
		"fence after a list marker":      {"- [ ] A\n  1. ```sh\n     cmd\n     ```\n- [ ] B\n", "A|B"},
		"fence in a plain bullet":        {"- ```sh\n  - [ ] no\n  ```\n- [ ] A\n", "A"},
		"fence as the item's own text":   {"- [ ] ```\n  - [ ] no\n  ```\n- [ ] A\n", "A"},
		"unclosed fence ends with item":  {"- [ ] A\n  ```\n  x\n\n- [ ] B\n", "A|B"},
		"unclosed fence at the top":      {"- [ ] A\n\n```\n- [ ] no\n", "A"},
		"children of an empty item":      {"- [ ]\n  - [ ] child\n- [ ] ok\n", "child|ok"},
		"comment at the top":             {"<!--\n- [ ] no\n## Now\n-->\n- [ ] A\n", "A"},
		"comment with text beside it":    {"<!-- old\n\n- [ ] no\n- [ ] no -->\n- [ ] A\n", "A"},
		"comment in an item":             {"- [ ] A\n  <!--\n  - [ ] no\n  -->\n- [ ] B\n", "A|B"},
		"comment under a ticked item":    {"- [x] P\n  <!--\n  - [ ] no\n  -->\n  - [ ] A\n", "A"},
		"comment after a list marker":    {"- <!--\n  - [ ] no\n  -->\n- [ ] A\n", "A"},
		"unclosed comment ends too":      {"- [ ] A\n  <!--\n  x\n\n- [ ] B\n", "A|B"},
		"unclosed under a ticked item":   {"- [x] P\n  <!--\n  x\n- [ ] A\n", "A"},
		"comment on one line":            {"<!-- x -->\n- [ ] A\n", "A"},
		"comment opener in an item":      {"- [ ] Explain <!-- here\n- [ ] B\n", "Explain <!-- here|B"},
		"comment after an item's text":   {"- [ ] A <!-- old\n- [ ] no\n## Optional\n  - [ ] no\n-->\n- [ ] B\n", "A <!-- old|B"},
		"comment after a ticked item":    {"- [x] P <!--\n  - [ ] no\n\n- [ ] no\n-->\n- [ ] A\n", "A"},
		"comment after a nested line":    {"- [ ] A\n  - see <!--\n- [ ] no\n-->\n- [ ] B\n", "A|B"},
		"comment after a paragraph":      {"Text <!--\n- [ ] no\n-->\n- [ ] A\n", "A"},
		"comment after a heading":        {"## Now <!--\n- [ ] no\n-->\n- [ ] A\n", "A"},
		"second comment on a line":       {"- [ ] A <!-- x --> <!--\n- [ ] no\n-->\n- [ ] B\n", "A <!-- x --> <!--|B"},
		"second comment after a first":   {"<!-- x --> <!--\n- [ ] no\n-->\n- [ ] A\n", "A"},
		"comment opened as one closes":   {"- [ ] A <!--\n--> <!--\n- [ ] no\n-->\n- [ ] B\n", "A <!--|B"},
		"whole comment after an item":    {"- [ ] A <!-- x -->\n- [ ] B\n<!-- y -->\n", "A <!-- x -->|B"},
		"comment opener in code":         {"- [ ] Explain `<!--` and ``a`<!--``\n- [ ] B\n<!-- y -->\n", "Explain <!-- and a<!--|B"},
		"escaped comment opener":         {"- [ ] Explain \\<!-- here\n- [ ] B\n<!-- y -->\n", "Explain \\<!-- here|B"},
		"comment after a lone backtick":  {"- [ ] A ` <!--\n- [ ] no\n-->\n- [ ] B\n", "A <!--|B"},
		"stray opener before a comment":  {"- [ ] A <!-- x\n- [ ] B\n<!-- y -->\n- [ ] C\n", "A <!-- x|B|C"},
		"stray opener before a diagram":  {"- [ ] A <!-- x\n- [ ] B\n\n```mermaid\nA --> B\n```\n\n- [ ] C\n", "A <!-- x|B|C"},
		"fence in a late comment":        {"- [ ] A <!--\n```\nx --> y\n```\n- [ ] no\n-->\n- [ ] B\n", "A <!--|B"},
		"code span over two lines":       {"- [ ] Use `a\n  b <!-- c` d\n- [ ] B\n- [ ] C <!-- n -->\n", "Use a|B|C <!-- n -->"},
		"comment opener in a fence":      {"```\n<!--\n```\n- [ ] A\n", "A"},
		"parentheses in a link target":   {"- [ ] Read [Go](https://x.test/Go_(language)) and [b](https://x.test/b)\n", "Read Go and b"},
		"parentheses around a link":      {"- [ ] Read (see [Go](https://x.test/go)) now\n", "Read (see Go) now"},
		"single emphasis":                {"- [ ] *Right* *now* _or_ *never* _see snake_case_, (*x*) ***y***\n", "Right now or never see snake_case, (x) y"},
		"emphasis around code":           {"- [ ] *run `a_*b*_c` now*\n", "run a_*b*_c now"},
		"marks that are not emphasis":    {"- [ ] snake_case_name _x 2*3*4 5 * 6 * 7 *.go \\*z\\*\n", "snake_case_name _x 2*3*4 5 * 6 * 7 *.go \\*z\\*"},
		"underscores in code and a name": {"- [ ] run `__init__.py` and a__b__c then __stop__\n", "run __init__.py and a__b__c then stop"},
	} {
		var titles []string
		for _, it := range ParseChecklist(tc.doc).Items {
			titles = append(titles, it.Title)
		}
		if got := strings.Join(titles, "|"); got != tc.want {
			t.Errorf("%s: items %q, want %q", name, got, tc.want)
		}
	}
}

// A paragraph after a late comment is not one of the item's steps.
func TestParseChecklist_LateCommentEndsTheParagraph(t *testing.T) {
	items := ParseChecklist("- [ ] A <!--\n\n-->\npara\n- [ ] B\n").Items
	if len(items) != 2 || items[0].Steps != "-->" {
		t.Errorf("items = %+v, want A with only the comment's end as steps, and B", items)
	}
}

func TestHeadingBucket(t *testing.T) {
	for h, want := range map[string]Bucket{
		"Now": BucketNow, "NOW:": BucketNow, "🔥 Now (blocking)": BucketNow, "Now - today": BucketNow,
		"When you have 10 minutes": BucketSoon, "Soon": BucketSoon, "Coming": BucketComing, "Coming soon": BucketComing,
		"Nowhere": "", "Soon-to-be-removed": "", "Now what": "", "Optional extras": "", "": "", "Done": "",
	} {
		if got := headingBucket(h); got != want {
			t.Errorf("headingBucket(%q) = %q, want %q", h, got, want)
		}
	}
}

func TestParseLinearIssue(t *testing.T) {
	for _, raw := range []string{
		"https://linear.app/acme/issue/ENG-12",
		"https://linear.app/Acme/issue/eng-12/some-title-slug?x=1#comment-1",
		" https://linear.app/acme/issue/ENG-12/ ",
	} {
		got, err := ParseLinearIssue(raw)
		if err != nil || got.URL != "https://linear.app/acme/issue/ENG-12" || got.ID != "ENG-12" {
			t.Errorf("ParseLinearIssue(%q) = %+v, %v", raw, got, err)
		}
	}
	for _, raw := range []string{
		"", "ENG-12", "http://linear.app/acme/issue/ENG-12", "https://linear.app.evil.test/acme/issue/ENG-12",
		"https://user@linear.app/acme/issue/ENG-12", "https://linear.app/acme/project/ENG-12", "https://linear.app/acme/issue/12",
		"https://linear.app/acme/issue/ENG-12/a/b", "https://linear.app/acme/issue",
	} {
		if got, err := ParseLinearIssue(raw); err == nil {
			t.Errorf("ParseLinearIssue(%q) = %+v, want an error", raw, got)
		}
	}
}
