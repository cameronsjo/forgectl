package docs

import (
	"html"
	"regexp"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// A foldable callout ("> [!tip]- Title", vault roots only) renders as a
// native <details>: "-" closed, "+" open. It is built on the parsed tree, so
// its markup passes the sanitizer with the rest of the page and nothing has
// to find the matching </blockquote> in sanitized HTML. The policy already
// admits <details open> and <summary>, for authors who write them by hand;
// this adds nothing to it. A callout with no fold sign stays a blockquote,
// built by transformCallouts.

var kindCalloutFold = ast.NewNodeKind("ObsidianCalloutFold")

// calloutFoldNode replaces the blockquote of a foldable callout. Its children
// are the callout's body. title is plain text, escaped when rendered.
type calloutFoldNode struct {
	ast.BaseBlock
	style calloutStyle
	title string
	open  bool
}

func (n *calloutFoldNode) Kind() ast.NodeKind { return kindCalloutFold }

func (n *calloutFoldNode) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, map[string]string{"Title": n.title}, nil)
}

// calloutFoldMarker matches a foldable callout's marker at the start of its
// first line. Group 1 is the type, group 2 the fold sign.
var calloutFoldMarker = regexp.MustCompile(`^\s*\[!(?i:(` + calloutAlternation(obsidianCalloutTiers) + `))\]([+-])`)

// calloutFoldTransformer turns each foldable callout's blockquote into a
// calloutFoldNode. It runs last: by then a block id is on the blockquote and
// a wikilink in the title is a node of its own.
type calloutFoldTransformer struct{}

func (calloutFoldTransformer) Transform(doc *ast.Document, reader text.Reader, pc parser.Context) {
	source := reader.Source()
	var quotes []ast.Node
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering && n.Kind() == ast.KindBlockquote {
			quotes = append(quotes, n)
		}
		return ast.WalkContinue, nil
	})
	for _, q := range quotes {
		foldCallout(q, source, pc)
	}
}

// foldCallout replaces blockquote q with a calloutFoldNode when its first
// paragraph opens with a fold marker, and leaves it alone otherwise.
func foldCallout(q ast.Node, source []byte, pc parser.Context) {
	p := q.FirstChild()
	if p == nil || p.Kind() != ast.KindParagraph || p.Lines().Len() == 0 {
		return
	}
	line := p.Lines().At(0)
	value := line.Value(source)
	m := calloutFoldMarker.FindSubmatchIndex(value)
	if m == nil {
		return
	}
	// (?i) folds more than ToLower undoes (U+017F), so a match can miss.
	style, ok := obsidianCalloutTiers[strings.ToLower(string(value[m[2]:m[3]]))]
	if !ok || !cutLeadingText(p, line.Start+m[1]-line.Padding) {
		return
	}
	n := &calloutFoldNode{style: style, title: takeCalloutTitle(p, source, pc), open: value[m[4]] == '+'}
	if n.title == "" {
		n.title = style.label
	}
	if id, ok := q.AttributeString("id"); ok {
		n.SetAttributeString("id", id)
	}
	if !p.HasChildren() {
		q.RemoveChild(q, p)
	}
	for c := q.FirstChild(); c != nil; c = q.FirstChild() {
		n.AppendChild(n, c)
	}
	q.Parent().ReplaceChild(q.Parent(), q, n)
}

// cutLeadingText removes p's inline text before source offset end. It changes
// nothing and reports false when anything but plain text sits there: "[!tip]"
// can be a reference link, and then it is not a marker.
func cutLeadingText(p ast.Node, end int) bool {
	var drop []ast.Node
	c := p.FirstChild()
	for ; c != nil; c = c.NextSibling() {
		t, ok := c.(*ast.Text)
		if !ok {
			return false
		}
		if t.Segment.Stop > end || t.SoftLineBreak() || t.HardLineBreak() {
			// The text the marker ends in, or the end of its line.
			t.Segment = t.Segment.WithStart(min(end, t.Segment.Stop))
			break
		}
		drop = append(drop, t)
		if t.Segment.Stop == end {
			break
		}
	}
	for _, t := range drop {
		p.RemoveChild(p, t)
	}
	return true
}

// takeCalloutTitle reads the rest of the marker's line as the callout's title
// and removes it from p, by calloutTitle's rule: plain text only. A line that
// holds any markup is left in the body and the title is "". A comment in the
// line is not on the page either way; its range is recorded in pc, as
// commentTransformer does for one it removes, so the index and the word count
// still leave it out.
func takeCalloutTitle(p ast.Node, source []byte, pc parser.Context) string {
	var title strings.Builder
	var taken []ast.Node
	var comments []text.Segment
scan:
	for c := p.FirstChild(); c != nil; c = c.NextSibling() {
		switch t := c.(type) {
		case *commentSpanNode:
			comments = append(comments, text.NewSegment(t.Start, t.Stop))
			taken = append(taken, c)
		case *ast.Text:
			appendRenderedText(&title, t, source)
			taken = append(taken, c)
			if t.SoftLineBreak() || t.HardLineBreak() {
				break scan
			}
		default:
			trimLeadingSpace(p, source)
			return ""
		}
	}
	for _, c := range taken {
		p.RemoveChild(p, c)
	}
	if len(comments) > 0 {
		pc.Set(removedCommentsKey, append(removedComments(pc), comments...))
	}
	return strings.TrimSpace(title.String())
}

// trimLeadingSpace drops the space between a marker and the title line left
// in the body.
func trimLeadingSpace(p ast.Node, source []byte) {
	if t, ok := p.FirstChild().(*ast.Text); ok {
		t.Segment = t.Segment.TrimLeftSpace(source)
	}
}

// renderCalloutFold writes the container and its summary. Everything in it is
// this package's own markup except the title, escaped here, and the block id,
// whose characters blockIDPattern limits.
func renderCalloutFold(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	c, ok := n.(*calloutFoldNode)
	if !ok {
		return ast.WalkContinue, nil
	}
	if !entering {
		_, _ = w.WriteString("</details>\n")
		return ast.WalkContinue, nil
	}
	_, _ = w.WriteString("<details")
	if v, ok := c.AttributeString("id"); ok {
		if id, ok := v.([]byte); ok {
			_, _ = w.WriteString(` id="` + html.EscapeString(string(id)) + `"`)
		}
	}
	_, _ = w.WriteString(` class="callout ` + c.style.tier + `"`)
	if c.open {
		_, _ = w.WriteString(` open=""`)
	}
	_, _ = w.WriteString(`><summary class="callout-title"><svg viewBox="0 0 24 24">` + c.style.icon + `</svg> ` +
		html.EscapeString(c.title) + "</summary>\n")
	return ast.WalkContinue, nil
}
