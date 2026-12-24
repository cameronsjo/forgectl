package docs

import (
	"bytes"
	"html"
	"regexp"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	"go.abhg.dev/goldmark/wikilink"
)

// A foldable callout ("> [!tip]- Title", vault roots only) renders as a
// native <details>: "-" closed, "+" open. It is built on the parsed tree, so
// its markup passes the sanitizer with the rest of the page and nothing has
// to find the matching </blockquote> in sanitized HTML. The policy already
// admits <details open> and <summary>, for authors who write them by hand;
// this adds nothing to it. A callout with no fold sign stays a blockquote,
// built by transformCallouts.

var (
	kindCalloutFold  = ast.NewNodeKind("ObsidianCalloutFold")
	kindCalloutTitle = ast.NewNodeKind("ObsidianCalloutTitle")
)

// calloutFoldNode replaces the blockquote of a foldable callout. Its first
// child is a calloutTitleNode and the rest are the callout's body.
type calloutFoldNode struct {
	ast.BaseBlock
	tier string
	open bool
}

func (n *calloutFoldNode) Kind() ast.NodeKind { return kindCalloutFold }

func (n *calloutFoldNode) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, map[string]string{"Tier": n.tier}, nil)
}

// calloutTitleNode is a foldable callout's title. It renders as text, which
// is plain and escaped when written. Its children are the inline nodes the
// text was read from: they render nothing, but the link scan and the word
// count still find the embeds and comments among them.
type calloutTitleNode struct {
	ast.BaseBlock
	icon, text string
}

func (n *calloutTitleNode) Kind() ast.NodeKind { return kindCalloutTitle }

func (n *calloutTitleNode) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, map[string]string{"Text": n.text}, nil)
}

// calloutFoldMarker matches a foldable callout's marker at the start of its
// first line. Group 1 is the type, group 2 the fold sign.
var calloutFoldMarker = regexp.MustCompile(`^\s*\[!(?i:(` + calloutAlternation(obsidianCalloutTiers) + `))\]([+-])`)

// calloutFoldTransformer turns each foldable callout's blockquote into a
// calloutFoldNode. It runs last: by then a block id is on the blockquote and
// a wikilink in the title is a node of its own.
type calloutFoldTransformer struct{}

func (calloutFoldTransformer) Transform(doc *ast.Document, reader text.Reader, _ parser.Context) {
	source := reader.Source()
	var quotes []ast.Node
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering && n.Kind() == ast.KindBlockquote {
			quotes = append(quotes, n)
		}
		return ast.WalkContinue, nil
	})
	for _, q := range quotes {
		foldCallout(q, source)
	}
}

// foldCallout replaces blockquote q with a calloutFoldNode when its first
// paragraph opens with a fold marker, and leaves it alone otherwise.
func foldCallout(q ast.Node, source []byte) {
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
	title := takeCalloutTitle(p, source)
	title.icon = style.icon
	if title.text == "" {
		title.text = style.label
	}
	n := &calloutFoldNode{tier: style.tier, open: value[m[4]] == '+'}
	n.AppendChild(n, title)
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

// takeCalloutTitle moves the rest of the marker's line out of p and into a
// title node, by calloutTitle's rule: plain text only. An embed counts as
// text, since the reader shows its source, and a comment of either kind as
// nothing. A line that holds any other markup stays in the body, and the
// title's text is "".
func takeCalloutTitle(p ast.Node, source []byte) *calloutTitleNode {
	title := &calloutTitleNode{}
	var b strings.Builder
	var taken []ast.Node
scan:
	for c := p.FirstChild(); c != nil; c = c.NextSibling() {
		switch t := c.(type) {
		case *commentSpanNode:
		case *ast.RawHTML:
			if t.Segments.Len() == 0 || !bytes.HasPrefix(source[t.Segments.At(0).Start:], []byte("<!--")) {
				trimLeadingSpace(p, source)
				return title
			}
		case *wikilink.Node:
			start, stop, ok := wikilinkSourceRange(t, source)
			if !t.Embed || !ok {
				trimLeadingSpace(p, source)
				return title
			}
			b.Write(source[start:stop])
		case *ast.Text:
			appendRenderedText(&b, t, source)
			if t.SoftLineBreak() || t.HardLineBreak() {
				taken = append(taken, c)
				break scan
			}
		default:
			trimLeadingSpace(p, source)
			return title
		}
		taken = append(taken, c)
	}
	for _, c := range taken {
		title.AppendChild(title, c)
	}
	title.text = strings.TrimSpace(b.String())
	return title
}

// trimLeadingSpace drops the space between a marker and the title line left
// in the body.
func trimLeadingSpace(p ast.Node, source []byte) {
	if t, ok := p.FirstChild().(*ast.Text); ok {
		t.Segment = t.Segment.TrimLeftSpace(source)
	}
}

// renderCalloutFold writes the container. The id is a block id, whose
// characters blockIDPattern limits; the rest is this package's own markup.
//
// The body sits in a <div>, whose end tag also closes whatever raw HTML the
// author left open in it. Without one, this node's </details> would close an
// author's unclosed <details> instead, and the rest of the note would fold
// away with the callout.
func renderCalloutFold(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	c, ok := n.(*calloutFoldNode)
	if !ok {
		return ast.WalkContinue, nil
	}
	if !entering {
		_, _ = w.WriteString("</div></details>\n")
		return ast.WalkContinue, nil
	}
	_, _ = w.WriteString("<details")
	if v, ok := c.AttributeString("id"); ok {
		if id, ok := v.([]byte); ok {
			_, _ = w.WriteString(` id="` + html.EscapeString(string(id)) + `"`)
		}
	}
	_, _ = w.WriteString(` class="callout ` + c.tier + `"`)
	if c.open {
		_, _ = w.WriteString(` open=""`)
	}
	_, _ = w.WriteString(">")
	return ast.WalkContinue, nil
}

// renderCalloutTitle writes the summary and opens the body's <div>, which
// renderCalloutFold closes.
func renderCalloutTitle(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if t, ok := n.(*calloutTitleNode); ok && entering {
		_, _ = w.WriteString(`<summary class="callout-title"><svg viewBox="0 0 24 24">` + t.icon + `</svg> ` +
			html.EscapeString(t.text) + "</summary>\n" + `<div class="callout-body">` + "\n")
	}
	return ast.WalkSkipChildren, nil
}
