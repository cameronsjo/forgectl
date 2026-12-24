package docs

import (
	"regexp"
	"strings"
	"testing"
)

// renderTrim is renderKind with the line breaks between block tags removed,
// so a case can spell its markup on one line.
func renderTrim(t *testing.T, src string, kind RootKind) string {
	t.Helper()
	return strings.ReplaceAll(renderKind(t, src, kind), ">\n<", "><")
}

// TestRenderVault_FoldableCallout: "-" after a callout marker renders a closed
// <details>, "+" an open one, and no marker the blockquote it always was.
func TestRenderVault_FoldableCallout(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"closed", "> [!tip]- More\n> body\n", `<details class="callout tip"><summary class="callout-title">`},
		{"open", "> [!tip]+ More\n> body\n", `<details class="callout tip" open=""><summary class="callout-title">`},
		{"any case, alias", "> [!FAQ]- More\n> body\n", `<details class="callout note"><summary class="callout-title">`},
		{"block id", "> [!tip]- More\n> body\n\n^co\n", `<details id="^co" class="callout tip"><summary class="callout-title">`},
		{"alias with the default label", "> [!attention]-\n> body\n", `</svg> Attention</summary><div class="callout-body"><p>body</p></div></details>`},
		{"no fold sign", "> [!tip] More\n> body\n", `<blockquote class="callout tip"><div class="callout-title">`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := renderTrim(t, c.src, RootVault)
			if !strings.Contains(out, c.want) {
				t.Errorf("want %s in:\n%s", c.want, out)
			}
			if !strings.Contains(out, "<p>body</p>") || strings.Contains(out, "[!") {
				t.Errorf("body lost or marker left in:\n%s", out)
			}
		})
	}
}

// TestRenderVault_FoldableCalloutMatchesPlain: apart from the container, a
// foldable callout has the title and the body the same callout has without
// its fold sign. The two take different paths (calloutFoldTransformer on the
// tree, transformCallouts on the HTML), so this is what keeps them in step.
func TestRenderVault_FoldableCalloutMatchesPlain(t *testing.T) {
	split := regexp.MustCompile(`(?s)</svg> (.*?)</(?:div|summary)>(.*)</(?:blockquote|details)>`)
	bodies := []string{
		"> [!tip]%s\n> body\n",
		"> [!tip]%s My title\n> body\n> more\n",
		"> [!tip]%s Hard  \n> body\n",
		"> [!tip]%s A & B &#62; \\<b\\>x\\</b\\>\n> body\n",
		"> [!tip]%s x &nbsp;\n> body\n",
		"> [!tip]%s *em* t\n> body\n",
		"> [!tip]%s t `code`\n> body\n",
		"> [!tip]%s see [[x]]\n> body\n",
		"> [!tip]%s a #tag\n> body\n",
		"> [!tip]%s a %%%%hidden%%%% b\n> body\n",
		"> [!tip]%s %%%%hidden%%%%\n> body\n",
		"> [!tip]%s Title\n>\n> - a\n> - b\n",
		"> [!tip]%s Title\n>\n> ## Head\n>\n> ```go\n> x := 1\n> ```\n",
		"> [!tip]%s Title\n> body\n>\n> > [!warning] Inner\n> > deep\n",
		"> [!tip]%s <script>x</script>\n> body\n",
		"> [!tip]%s See ![[pic.png]]\n> body\n",
		"> [!tip]%s <!-- note --> T\n> body\n",
	}
	parts := func(out string) (string, string) {
		m := split.FindStringSubmatch(out)
		if m == nil {
			t.Fatalf("no callout in %s", out)
		}
		// A title-only first paragraph is left empty by the HTML path and
		// dropped by the tree path; neither shows anything.
		// Nor does whitespace at the start of a paragraph.
		body := strings.ReplaceAll(m[2], "<p>\n", "<p>")
		// The fold's body wrapper is part of the container.
		if in, ok := strings.CutPrefix(body, `<div class="callout-body">`); ok {
			body = strings.TrimSuffix(in, "</div>")
		}
		return m[1], strings.TrimSpace(strings.Replace(body, "<p></p>", "", 1))
	}
	for _, b := range bodies {
		src := func(sign string) string {
			return strings.ReplaceAll(strings.Replace(b, "%s", sign, 1), "%%%%", "%%")
		}
		title, body := parts(renderTrim(t, src(""), RootVault))
		for _, sign := range []string{"-", "+"} {
			out := renderTrim(t, src(sign), RootVault)
			if !strings.Contains(out, "<details ") {
				t.Errorf("%q did not fold: %s", src(sign), out)
				continue
			}
			gotTitle, gotBody := parts(out)
			if gotTitle != title || gotBody != body {
				t.Errorf("%q\n title %q, plain %q\n body  %q\n plain %q", src(sign), gotTitle, title, gotBody, body)
			}
		}
	}
}

// TestRenderVault_NestedFoldableCallouts: a fold inside a fold keeps its own
// state and stays inside the outer one.
func TestRenderVault_NestedFoldableCallouts(t *testing.T) {
	out := renderTrim(t, "> [!note]- Outer\n> a\n>\n> > [!bug]+ Inner\n> > b\n\nafter\n", RootVault)
	outer := strings.Index(out, `<details class="callout note">`)
	inner := strings.Index(out, `<details class="callout danger" open="">`)
	after := strings.Index(out, "<p>after</p>")
	if outer < 0 || inner < outer || after < inner || strings.Count(out[:after], "</details>") != 2 {
		t.Errorf("nesting lost:\n%s", out)
	}
}

// TestRenderVault_FoldableCalloutContainsItsBody: raw HTML the author left
// open in the body must not pull the rest of the note into a closed callout.
func TestRenderVault_FoldableCalloutContainsItsBody(t *testing.T) {
	for _, open := range []string{"<details><summary>x</summary>", "<div>", "<b>", "<ul><li>"} {
		out := renderTrim(t, "> [!tip]- T\n> "+open+"\n> body\n\n## After\n\nrest\n", RootVault)
		at := strings.Index(out, `<h2 id="after">`)
		if at < 0 {
			t.Fatalf("%s: heading lost: %s", open, out)
		}
		if opened, closed := strings.Count(out[:at], "<details"), strings.Count(out[:at], "</details>"); opened != closed {
			t.Errorf("%s: the note after the callout is inside it: %s", open, out)
		}
	}
}

// TestRender_FoldSignLeftAlone: what is not a foldable callout is not made
// into one.
func TestRender_FoldSignLeftAlone(t *testing.T) {
	cases := []struct {
		name, src string
		kind      RootKind
	}{
		{"docs root", "> [!NOTE]- x\n> body\n", RootDocs},
		{"unknown type", "> [!bogus]- x\n> body\n", RootVault},
		{"long s", "> [!ſummary]- x\n> body\n", RootVault},
		{"not first", "> text\n> [!tip]- x\n", RootVault},
		{"no quote", "[!tip]- x\n", RootVault},
		{"escaped", "> \\[!tip]- x\n> body\n", RootVault},
		{"reference link", "> [!tip]- x\n> body\n\n[!tip]: https://example.com\n", RootVault},
		{"code", "> `[!tip]-` x\n", RootVault},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if out := renderKind(t, c.src, c.kind); strings.Contains(out, "<details") {
				t.Errorf("folded: %s", out)
			}
		})
	}
}

// TestRenderVault_FoldableCalloutKeepsIndex: folding moves nodes, so the scan
// must still see the headings, links and comments inside, and a comment in
// the title must stay out of the page and the word count.
func TestRenderVault_FoldableCalloutKeepsIndex(t *testing.T) {
	const src = "> [!tip]- Title ![[pic.png]] %%secret ^gone%%\n> see [[Other]]\n>\n> ## Inside\n"
	scan, err := scanBodyFor(RootVault, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(scan.headings) != 1 || scan.headings[0].Slug != "inside" {
		t.Errorf("headings = %+v", scan.headings)
	}
	if len(scan.links) != 2 || scan.links[0].Path != "pic.png" || scan.links[1].Path != "Other" || scan.links[1].Line != 2 {
		t.Errorf("links = %+v", scan.links)
	}
	if len(scan.hidden) != 1 {
		t.Errorf("hidden = %+v, want the title's comment", scan.hidden)
	}
	doc, err := RenderDocFor(RootVault, []byte(src), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(doc.HTML, "secret") {
		t.Errorf("comment shown: %s", doc.HTML)
	}
	if len(doc.Outline) != 1 || doc.Outline[0].ID != "inside" {
		t.Errorf("outline = %+v", doc.Outline)
	}
	plain, err := RenderDocFor(RootVault, []byte(strings.Replace(src, "]-", "]", 1)), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Words != plain.Words {
		t.Errorf("words = %d, want %d as without the fold sign", doc.Words, plain.Words)
	}
}
