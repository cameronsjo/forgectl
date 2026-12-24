// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package deskweb

import (
	"bytes"
	"html/template"
	"net/url"
	"strings"
	"unicode"

	"github.com/microcosm-cc/bluemonday"

	"github.com/cameronsjo/forgectl/internal/desk/ask"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// markdown renders ask steps. Raw HTML in the source is NOT passed through:
// goldmark's default renderer (no html.WithUnsafe) replaces every raw HTML
// block and inline tag with a comment, so an agent's <script> or <img
// onerror> never becomes markup. The sanitizer below is the second layer.
var markdown = goldmark.New(
	goldmark.WithExtensions(extension.Strikethrough, extension.Linkify, extension.Table),
	goldmark.WithParserOptions(parser.WithASTTransformers(util.Prioritized(linkHosts{}, 100))),
)

// linkHosts appends " (host)" as plain text after every markdown link whose
// label is not its own URL, so an agent cannot label one site as another on
// a phone, where there is no hover to show the address. A link that shows its
// own URL, a bare address included, gets it only when the host reads
// differently from the name a browser opens (disguisedHost).
type linkHosts struct{}

func (linkHosts) Transform(doc *ast.Document, reader text.Reader, _ parser.Context) {
	var links []*ast.Link
	var bare []*ast.AutoLink
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		switch l := n.(type) {
		case *ast.Link:
			if entering {
				links = append(links, l)
			}
		case *ast.AutoLink:
			if entering && l.AutoLinkType == ast.AutoLinkURL {
				bare = append(bare, l)
			}
		}
		return ast.WalkContinue, nil
	})
	src := reader.Source()
	for _, l := range bare {
		insertHost(l, disguisedHost(string(l.URL(src))))
	}
	for _, l := range links {
		if string(linkText(l, src)) == string(l.Destination) {
			insertHost(l, disguisedHost(string(l.Destination)))
			continue
		}
		host := ask.DisplayHost(string(l.Destination))
		if host == "" {
			// Not a link the page will show (the sanitizer drops it), or a
			// host with no safe display form: say so beside the label.
			host = unsafeHost
		}
		insertHost(l, host)
	}
}

// unsafeHost stands for a host ask.DisplayHost has no safe form of.
const unsafeHost = "unsafe address"

// insertHost puts " (host)" after n, or nothing for "".
func insertHost(n ast.Node, host string) {
	if host != "" {
		n.Parent().InsertAfter(n.Parent(), n, ast.NewString([]byte(" ("+host+")")))
	}
}

// disguisedHost is the host to show beside a link that already shows its own
// URL: "" when the URL's host is the name a browser opens, else that name in
// punycode, so a look-alike Unicode host is not taken for the real one. It
// compares the hosts, not the whole URL, so a URL cannot carry the punycode
// name in its path to hide the difference, and folds case for ASCII only,
// since Unicode folding takes "ſ" for "s". A host with no safe display form is
// "unsafe address".
func disguisedHost(raw string) string {
	host := ask.DisplayHost(raw)
	if host == "" {
		return unsafeHost
	}
	u, err := url.Parse(raw)
	if err == nil && isASCII(u.Host) && strings.EqualFold(u.Host, host) {
		return ""
	}
	return host
}

func isASCII(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r > unicode.MaxASCII }) < 0
}

// linkText is the plain text of a link's label.
func linkText(n ast.Node, src []byte) []byte {
	var out []byte
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if t, ok := c.(*ast.Text); ok {
			out = append(out, t.Segment.Value(src)...)
			continue
		}
		out = append(out, linkText(c, src)...)
	}
	return out
}

// sanitizer is a closed allowlist, built from nothing rather than narrowed
// from UGCPolicy: text formatting, lists, code, quotes, tables, and links to
// absolute http(s) URLs only. No images (a remote image is a tracking pixel
// an agent could plant), no relative URLs, no ids or classes, no style.
var sanitizer = func() *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowElements("p", "br", "strong", "em", "b", "i", "del", "s", "code", "pre",
		"blockquote", "ul", "ol", "li", "h1", "h2", "h3", "h4", "h5", "h6", "hr",
		"table", "thead", "tbody", "tr", "th", "td")
	p.AllowAttrs("href").OnElements("a")
	p.AllowURLSchemes("http", "https")
	p.RequireParseableURLs(true)
	p.AllowRelativeURLs(false)
	p.RequireNoFollowOnLinks(true)
	p.RequireNoReferrerOnLinks(true)
	p.AddTargetBlankToFullyQualifiedLinks(true)
	return p
}()

// renderSteps turns untrusted markdown into inert HTML.
func renderSteps(src string) template.HTML {
	if src == "" {
		return ""
	}
	var buf bytes.Buffer
	if err := markdown.Convert([]byte(src), &buf); err != nil {
		// Fall back to the escaped source: never the raw bytes.
		return template.HTML("<pre>" + template.HTMLEscapeString(src) + "</pre>") //nolint:gosec // G203: escaped above
	}
	return template.HTML(sanitizer.SanitizeBytes(buf.Bytes())) //nolint:gosec // G203: sanitized by a closed allowlist
}
