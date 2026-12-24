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

func TestParseChecklist_KeysSurviveEdits(t *testing.T) {
	key := func(doc, title string, nth int) string {
		t.Helper()
		for _, it := range ParseChecklist(doc).Items {
			if it.Title == title {
				if nth == 0 {
					return it.Key
				}
				nth--
			}
		}
		t.Fatalf("no %q in %q", title, doc)
		return ""
	}
	base := key("## Now\n- [ ] Approve the key\n", "Approve the key", 0)
	for name, doc := range map[string]string{
		"moved to another section": "## Optional\n- [ ] Other\n- [ ] Approve the key\n",
		"new steps":                "## Now\n- [ ] Approve the key\n  - see the page\n",
		"respaced":                 "## Now\n* [ ]  Approve   the key  \n",
	} {
		if got := key(doc, "Approve the key", 0); got != base {
			t.Errorf("%s: key changed", name)
		}
	}
	if key("## Now\n- [ ] Approve the keys\n", "Approve the keys", 0) == base {
		t.Error("a reworded item kept its key")
	}
	// Two like items are two asks, and ticking the first keeps the second's key.
	two := "- [ ] Sign in\n- [ ] Sign in\n"
	second := key(two, "Sign in", 1)
	if key(two, "Sign in", 0) == second {
		t.Error("two like items share a key")
	}
	// So does ticking a parent whose nested box has the same text.
	if key("- [ ] P\n  - [ ] Sign in\n- [ ] Sign in\n", "Sign in", 0) != key("- [x] P\n  - [ ] Sign in\n- [ ] Sign in\n", "Sign in", 1) {
		t.Error("ticking a parent changed a later like item's key")
	}
	// Boxes under another box count apart, whether that box is ticked or not,
	// so adding or removing one changes no outer item's key.
	alone := key("- [ ] P\n- [ ] Sign in\n", "Sign in", 0)
	for name, tc := range map[string]struct {
		doc string
		nth int
	}{
		"nested":                       {"- [ ] P\n  - [ ] Sign in\n- [ ] Sign in\n", 0},
		"nested, ticked":               {"- [ ] P\n  - [x] Sign in\n- [ ] Sign in\n", 0},
		"nested under a ticked parent": {"- [x] P\n  - [ ] Sign in\n- [ ] Sign in\n", 1},
		"nested past a paragraph":      {"- [x] P\n\n  text\n\n  - [ ] Sign in\n- [ ] Sign in\n", 1},
		"nested past a fence":          {"- [x] P\n  ```\n  x\n  ```\n  - [ ] Sign in\n- [ ] Sign in\n", 1},
		"nested past a heading":        {"- [x] P\n  # H\n  - [ ] Sign in\n- [ ] Sign in\n", 1},
	} {
		if key(tc.doc, "Sign in", tc.nth) != alone {
			t.Errorf("%s: a box under another one changed an outer like item's key", name)
		}
	}
	under := "- [x] P\n  - [ ] Sign in\n- [ ] Sign in\n"
	if key(under, "Sign in", 0) == key(under, "Sign in", 1) {
		t.Error("a nested item and an outer like item share a key")
	}
	// Ticking a parent keeps a later box outer or nested, as it was.
	for name, rest := range map[string]string{
		"after a paragraph": "\ntext\n\n  - [ ] Sign in\n- [ ] Sign in\n",
		"after a heading":   "# H\n  - [ ] Sign in\n- [ ] Sign in\n",
		"after a fence":     "```\n```\n  - [ ] Sign in\n- [ ] Sign in\n",
		"after a bullet":    "- q\n  - [ ] Sign in\n- [ ] Sign in\n",
	} {
		if key("- [ ] P\n"+rest, "Sign in", 0) != alone {
			t.Errorf("%s: an indented box after the item ended counts as nested in it", name)
		}
		for nth := range 2 {
			if key("- [ ] P\n"+rest, "Sign in", nth) != key("- [x] P\n"+rest, "Sign in", nth) {
				t.Errorf("%s: ticking the item above changed like item %d's key", name, nth)
			}
		}
	}
	if key("- [ ] See [PR](https://x.test/a_(1))\n", "See PR", 0) == key("- [ ] See [PR](https://x.test/a_(2))\n", "See PR", 0) {
		t.Error("an item that links another page in parentheses kept its key")
	}
	if key("- [ ] See [PR](<https://x.test/1>)\n", "See PR", 0) != key("- [ ] See [PR](https://x.test/1)\n", "See PR", 0) {
		t.Error("angle brackets around a link target changed the key")
	}
	if key("- [ ] See [PR](https://x.test/1)\n", "See PR", 0) == key("- [ ] See [PR](https://x.test/2)\n", "See PR", 0) {
		t.Error("an item that links another page kept its key")
	}
	if key("- [x] Sign in\n- [ ] Sign in\n", "Sign in", 0) != second {
		t.Error("ticking the first like item changed the second's key")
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
		"comment opener in a fence":      {"```\n<!--\n```\n- [ ] A\n", "A"},
		"parentheses in a link target":   {"- [ ] Read [Go](https://x.test/Go_(language)) and [b](https://x.test/b)\n", "Read Go and b"},
		"parentheses around a link":      {"- [ ] Read (see [Go](https://x.test/go)) now\n", "Read (see Go) now"},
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
