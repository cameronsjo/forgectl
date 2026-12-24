package docs

import (
	"embed"
	"fmt"
	"html"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// recentCount is how many docs the "Recent" sidenav group shows.
const recentCount = 5

// homeRecentCount is how many docs the landing page's "Recently changed"
// table shows — Artificer's seven-item list cap.
const homeRecentCount = 7

// eventsPath is where the live-reload SSE stream is served. Declared as a
// constant because the embedded reload client (assets/reload.js) must agree
// with it.
const eventsPath = "/events"

// reloadMessage is the single SSE payload the server ever sends. The client
// treats any message as "re-read this page", so the content carries no
// information the client acts on differently — it exists to be legible in
// devtools and in a curl of the endpoint.
const reloadMessage = "reload"

// locatePath answers "which URL serves the file at this path?" for
// `forgectl docs open`.
const locatePath = "/api/locate"

// contentSecurityPolicy is sent on EVERY response this handler produces, not
// just the rendered shell. The reader executes markdown the operator wrote —
// and, increasingly, markdown Claude wrote for them — so the sanitizer in
// render.go is the first line and this is the second: whatever the sanitizer
// were ever to let through still cannot reach off-origin.
//
// Directive by directive, because each is a decision and not a copied
// boilerplate line:
//
//   - default-src 'self' — the floor. Every fetch type without its own
//     directive below inherits same-origin-only.
//   - script-src 'self' — no 'unsafe-inline' (the shell has no inline
//     <script>; the sidenav filter was moved to assets/sidenav-filter.js
//     precisely so this could stay clean) and, deliberately, NO 'unsafe-eval'.
//     The vendored mermaid bundle contains exactly two Function-constructor
//     sites, both the `Function("return this")` globalThis polyfill, which
//     short-circuits on a real `globalThis` before ever constructing anything
//     in any browser this reader targets. Nothing here needs eval, so nobody
//     should add 'unsafe-eval' back "just in case" — the correct response to a
//     CSP eval violation is to find what started evaluating code. The
//     vendored KaTeX bundle has no eval and no Function constructor at all.
//   - style-src 'self' 'unsafe-inline' — FORCED, from two independent
//     directions, which is why neither can be fixed away alone. The shell
//     template carries layout style= attributes, and mermaid injects a <style>
//     element per rendered diagram with theme-computed CSS: it exposes no nonce
//     hook, and the content varies with the Artificer tokens, so no hash is
//     knowable ahead of the render. KaTeX output leans on it as well: every
//     rendered formula carries style= attributes for its measured heights and
//     offsets. Note what this does NOT reopen: the classic
//     CSS-based exfiltration (a selector whose background-image URL leaks what
//     it matched) is closed by img-src 'self', not by style-src.
//   - img-src 'self' data: — the one behavior CHANGE in this policy. A doc
//     referencing a remote image stops loading it (data: URIs still work, which
//     is what inline SVG and mermaid need). Judge that against the SERVED
//     corpus, not this repo: `docs serve` indexes whatever roots the operator
//     points it at (resolveDocsRoots), so a README with shields.io badges or a
//     doc embedding a remote diagram will render with those images broken.
//     That is the accepted cost of closing the tracking-beacon path render.go
//     documents as open by design under bluemonday's UGCPolicy — opening a
//     local document should not tell a third party you opened it. An operator
//     who needs remote images wants a policy knob, not a silently wider
//     default.
//   - font-src 'self' — named explicitly rather than left to default-src so a
//     later embedded font works without a policy edit, and so a remote font
//     (another beacon, and a fingerprinting surface) cannot slip in with it.
//   - connect-src 'self' — the live-reload EventSource is same-origin; nothing
//     else should be opening sockets.
//   - object-src 'none' — no <object>/<embed>; legacy plugin content is a
//     script-execution path this reader has no use for.
//   - base-uri 'none' — a <base> tag rewrites every relative URL on the page,
//     which would redirect the asset loads above. This does NOT fall back to
//     default-src, so omitting it would leave it unrestricted.
//   - form-action 'none' — the reader has no forms; an injected one cannot
//     POST anywhere. Also does NOT fall back to default-src.
//   - frame-ancestors 'none' — nothing may frame the reader, so a page cannot
//     clickjack a loopback origin it is otherwise unable to read.
const contentSecurityPolicy = "default-src 'self'; " +
	"script-src 'self'; " +
	"style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data:; " +
	"font-src 'self'; " +
	"connect-src 'self'; " +
	"object-src 'none'; " +
	"base-uri 'none'; " +
	"form-action 'none'; " +
	"frame-ancestors 'none'"

// locateResponse is the locate endpoint's payload. It deliberately does NOT
// echo an absolute path: Doc.AbsPath is documented as never being sent to a
// client, and the caller already knows the path it asked about.
type locateResponse struct {
	Root  string `json:"root"`
	Rel   string `json:"rel"`
	Title string `json:"title"`
}

// handleLocate maps an absolute filesystem path to the (root, rel) pair whose
// URL serves it, or 404 when the running index does not contain that file.
//
// Why the server answers this instead of the client computing it: the index is
// the single source of truth for what is servable — root labels (including the
// numeric disambiguation two same-named roots get), the walk's directory
// exclusions, and the single-file-root restriction all live here. A client that
// built URLs by string-joining a path onto a root would happily produce a URL
// for a file the server then refuses to serve, and would drift from the
// exclusion rules the moment either side changed. It also reflects live reload
// for free, because it reads the current index.
//
// On disclosure: this tells the caller whether a given path is indexed. That is
// membership only — never content, and never a path the caller did not already
// supply — and the caller is the operator on the same machine, reaching a
// loopback server that requires a bearer token whenever it is bound anywhere
// else. It hands a stranger nothing they could not learn by requesting the doc
// URL directly.
func handleLocate(store *Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw := r.URL.Query().Get("path")
		if raw == "" {
			http.Error(w, "missing path", http.StatusBadRequest)
			return
		}

		// Canonicalize the same way the indexer did, so the comparison is
		// like-for-like. A path that cannot be resolved is simply not indexed.
		resolved, err := filepath.EvalSymlinks(raw)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		resolved = filepath.Clean(resolved)

		doc, ok := store.Current().FindByAbsPath(resolved)
		if !ok {
			http.NotFound(w, r)
			return
		}

		// Title comes from an indexed file's own heading, so it is untrusted
		// text, and an operator curling this endpoint reads the response in a
		// terminal rather than through the shell's fetch. The escaping filter
		// is value-preserving, so the programmatic consumer in
		// discovery_http.go decodes exactly the same string either way.
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if err := termsafe.JSONEncoder(w).Encode(locateResponse{
			Root:  doc.RootLabel,
			Rel:   doc.RelPath,
			Title: doc.Title,
		}); err != nil {
			slog.Debug("docs: encoding locate response failed.", "error", err)
		}
	}
}

// NewHandler builds the complete `forgectl docs serve` HTTP handler over a
// Store holding the current Index: the doc-shell page, per-doc routes, the
// live-reload stream, the locate endpoint, and the embedded static assets. It is
// the docs package's sole exported handler constructor — security POLICY (Host
// allowlist, bearer token, anything a caller might configure differently) is the
// caller's job via internal/httpsrv middleware wrapped around this handler.
// The SecurityHeaders pair is different: X-Content-Type-Options and
// Content-Security-Policy are fixed, no-config hardening defaults for every
// response this handler ever produces — there is no deployment of this handler
// that wants them off, and the CSP is coupled to the markup and assets this
// package itself emits — so they are applied here rather than pushed out as an
// opt-in caller concern. "Every response THIS HANDLER produces" is the exact
// claim: a request the caller's middleware rejects before it arrives here is
// not covered, which is why SecurityHeaders is exported and the caller applies
// it outermost as well.
//
// A nil events Broker disables live reload — the stream endpoint 404s and
// nothing else changes. Full-text search is off without WithSearch: its route
// 404s too, and the page's search box then only filters titles.
func NewHandler(store *Store, events *Broker, opts ...HandlerOption) http.Handler {
	var o handlerOptions
	for _, opt := range opts {
		opt(&o)
	}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /assets/artificer.css", serveStaticCSS(artificerCSS))
	mux.HandleFunc("GET /assets/artificer-theme.js", serveStaticJS(artificerThemeJS))
	mux.HandleFunc("GET /assets/reload.js", serveStaticJS(reloadJS))
	mux.HandleFunc("GET /assets/mermaid.min.js", serveStaticJS(mermaidJS))
	mux.HandleFunc("GET /assets/mermaid-init.js", serveStaticJS(mermaidInitJS))
	mux.HandleFunc("GET /assets/svg-panzoom.js", serveStaticJS(panZoomJS))
	mux.HandleFunc("GET /assets/artificer-tree.js", serveStaticJS(artificerTreeJS))
	mux.HandleFunc("GET /assets/sidenav-filter.js", serveStaticJS(sidenavFilterJS))
	mux.HandleFunc("GET /assets/docs-search.js", serveStaticJS(docsSearchJS))
	mux.HandleFunc("GET /assets/nav-toggle.js", serveStaticJS(navToggleJS))
	mux.HandleFunc("GET /assets/chroma.css", serveStaticCSS(ChromaCSS()))
	mux.HandleFunc("GET /assets/diagram.css", serveStaticCSS(diagramCSS))
	// artificer.css names its fonts as url('assets/fonts/…') relative to
	// itself, which resolves to this doubled path.
	mux.HandleFunc("GET /assets/assets/fonts/{name}", serveWoff2(artificerFonts, "assets/fonts/"))
	mux.HandleFunc("GET /assets/katex/katex.min.js", serveStaticJS(katexJS))
	mux.HandleFunc("GET /assets/katex/katex.min.css", serveStaticCSS(katexCSS))
	// katex.min.css names its fonts as url(fonts/…), relative to itself.
	mux.HandleFunc("GET /assets/katex/fonts/{name}", serveWoff2(katexFonts, "assets/katex/fonts/"))
	mux.HandleFunc("GET /assets/math-init.js", serveStaticJS(mathInitJS))
	mux.HandleFunc("GET /assets/copy.js", serveStaticJS(copyJS))

	mux.HandleFunc("GET "+eventsPath, handleEvents(events))
	mux.HandleFunc("GET "+locatePath, handleLocate(store))
	if o.search != nil {
		mux.HandleFunc("GET "+searchPath, o.search.handler(store))
	}
	mux.HandleFunc("GET /doc/{root}/{rest...}", handleDoc(store))
	mux.HandleFunc("GET /{$}", handleIndexRoot(store))

	return SecurityHeaders(mux)
}

// handleEvents streams reload notifications to one browser as Server-Sent
// Events. It returns — releasing the connection — as soon as the client
// disconnects (request context canceled) or the Broker is closed at shutdown.
//
// Flushing goes through http.NewResponseController rather than a
// w.(http.Flusher) type assertion. The assertion form is the older idiom and it
// is brittle: any middleware that wraps the ResponseWriter without forwarding
// Flush turns SSE into a stream that buffers forever, and the failure mode is a
// page that simply never updates. ResponseController unwraps through wrappers.
func handleEvents(events *Broker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if events == nil {
			http.NotFound(w, r) // live reload not enabled for this server
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Connection", "keep-alive")
		// Defense in depth against a reverse proxy buffering the stream into
		// uselessness; harmless when nothing is proxying.
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)

		// Subscribe BEFORE writing the initial frame, not after. A Publish that
		// landed between the flush and the subscription would be delivered to
		// nobody for this client — the channel would not exist yet — so the
		// browser would sit on an open stream having silently missed the reload
		// that prompted it. Subscribing first cannot fail and costs nothing, and
		// it makes the window zero rather than small.
		sub, cancel := events.Subscribe()
		defer cancel()

		rc := http.NewResponseController(w)
		// A comment frame proves the stream is live before any file changes, so
		// EventSource fires onopen and the client stops waiting.
		if _, err := io.WriteString(w, ": connected\n\n"); err != nil {
			return
		}
		if err := rc.Flush(); err != nil {
			slog.Debug("docs: SSE stream could not be flushed; live reload unavailable for this client.", "error", err)
			return
		}

		for {
			select {
			case <-r.Context().Done():
				return // browser navigated away or closed the tab
			case msg, ok := <-sub:
				if !ok {
					return // broker closed: server is shutting down
				}
				if _, err := fmt.Fprintf(w, "data: %s\n\n", msg); err != nil {
					return
				}
				if err := rc.Flush(); err != nil {
					return
				}
			}
		}
	}
}

// SecurityHeaders sets the fixed, no-configuration response headers every
// response this handler produces carries. It wraps the whole mux rather than
// the shell renderer alone, so an asset, a JSON payload, and a 404 are covered
// on the same terms as a rendered doc — a header that protects only the page a
// developer remembered is the shape that fails later.
//
// It is exported because NewHandler is not the outermost layer in a real
// server: the caller wraps this handler in its own security middleware chain,
// and a request REJECTED there (a 403 from the Host allowlist or the cross-site
// gate, a 401 from the token check) never reaches this handler at all, so it
// would carry no headers. The caller applies this as the outermost middleware
// too, which makes "every response" literally true. Setting the same headers
// twice is idempotent, and keeping it inside NewHandler as well means the
// handler is still self-sufficient for any caller that wraps nothing.
//
// X-Content-Type-Options: nosniff stops a browser from MIME-sniffing a response
// body into a different content type than the Content-Type header declares (the
// classic vector is a browser deciding a text/plain or text/css response is
// actually HTML/JS and executing it) — irrelevant for the sanitized doc HTML
// this handler serves deliberately, but free insurance against a future
// response type this handler doesn't anticipate today.
//
// Content-Security-Policy is the second layer behind render.go's sanitizer; see
// contentSecurityPolicy above for why each directive is what it is.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
		next.ServeHTTP(w, r)
	})
}

func serveStaticCSS(body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache") // #93 PR1 has no cache-busting scheme yet; correctness over speed
		w.Write(body)
	}
}

// serveWoff2 serves one vendored woff2 from dir in fonts by file name. {name}
// is a single path segment, and embed.FS refuses any name that is not a file
// in that one directory, so there is no traversal to guard beyond the suffix
// check. Each font set is its own embed.FS holding only *.woff2, so one
// route cannot reach the other set or any non-font file.
func serveWoff2(fonts embed.FS, dir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if !strings.HasSuffix(name, ".woff2") {
			http.NotFound(w, r)
			return
		}
		body, err := fonts.ReadFile(dir + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "font/woff2")
		w.Header().Set("Cache-Control", "no-cache") // same as every other asset here
		// body is one of the embedded woff2 files, served as font/woff2 with
		// nosniff from SecurityHeaders: a browser never parses it as HTML.
		_, _ = w.Write(body) //nolint:gosec // G705: embedded font bytes, not request-derived content
	}
}

func serveStaticJS(body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(body)
	}
}

// handleIndexRoot renders the shell with the landing page — "/" itself
// never resolves to a specific doc, so it shows what is indexed instead: each
// root with its doc count, and the most recently changed docs.
func handleIndexRoot(store *Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		idx := store.Current()
		renderShell(w, idx, pageContext{Host: r.Host, Home: buildHome(idx)})
	}
}

// homeData is the landing page's content. Nil on doc pages.
type homeData struct {
	Roots  []homeRoot
	Recent []homeDoc
}

type homeRoot struct {
	Label string
	Count int
}

type homeDoc struct {
	Href     string
	Title    string
	Path     string
	Modified string
}

func buildHome(idx *Index) *homeData {
	all := idx.List() // already most-recently-modified first
	home := &homeData{}
	for _, root := range idx.Roots() {
		n := 0
		for _, d := range all {
			if d.RootLabel == root.Label {
				n++
			}
		}
		home.Roots = append(home.Roots, homeRoot{Label: root.Label, Count: n})
	}
	for _, d := range all[:min(homeRecentCount, len(all))] {
		home.Recent = append(home.Recent, homeDoc{
			Href:     docHref(d.RootLabel, d.RelPath),
			Title:    d.Title,
			Path:     d.RootLabel + "/" + d.RelPath,
			Modified: modifiedLabel(d.ModTime, time.Now()),
		})
	}
	return home
}

// handleDoc resolves {root}/{rest...} through the Index's traversal chain
// and renders the matched doc inside the shell. Every failure path — unknown
// root, traversal attempt, disallowed extension, an unreadable file — maps
// to the same 404; the docs-serving surface never distinguishes the reason
// to the client (forgectl#93's stated posture: a stranger on the loopback
// interface gets no hints about why a path didn't resolve).
func handleDoc(store *Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		root := r.PathValue("root")
		rest := r.PathValue("rest")

		// Load the index ONCE per request. Re-reading store.Current() later in
		// this handler would let a live-reload swap land mid-response, so the
		// doc could be resolved against one tree and the sidenav built from
		// another.
		idx := store.Current()

		// Open, not Resolve then open by path: resolution holds each
		// directory on the path as its own verified os.Root, and the file is
		// opened by its single name in the last one and must be the file
		// the walk approved. So neither a symlink nor a directory swapped
		// in after the check can redirect the read.
		f, _, err := idx.Open(root, rest)
		if err != nil {
			slog.Debug("docs: request did not resolve to a servable file.", "root", termsafe.SafePathMax(root, 0), "rest", termsafe.SafePathMax(rest, 0), "error", err)
			http.NotFound(w, r)
			return
		}

		source, tooLarge, err := readDocCapped(f)
		_ = f.Close()
		if err != nil {
			slog.Warn("docs: resolved path could not be read.", "error", err)
			http.NotFound(w, r)
			return
		}

		doc, found := idx.Find(root, rest)
		if tooLarge {
			// 200, not 413 or 404: the doc exists and the server is working
			// as designed; the reader shell (sidenav, outline chrome) must
			// still render around the notice. Refuse rather than truncate: a cut through a fence or table would
			// render something misleading. The notice names the doc as
			// root/rel only, never absPath, and links no raw file (the server
			// has no raw-file route).
			slog.Debug("docs: document exceeds render cap; served a notice.", "root", termsafe.SafePathMax(root, 0), "rest", termsafe.SafePathMax(rest, 0), "limit", renderCapBytes)
			renderShell(w, idx, pageContext{
				CurrentRoot: root,
				CurrentRel:  rest,
				DocTitle:    doc.Title,
				Host:        r.Host,
				Content:     template.HTML(tooLargeNoticeHTML(root + "/" + rest)), //nolint:gosec // fixed markup plus one html.EscapeString'd fragment
			})
			return
		}
		// The root's kind picks the dialect: a vault root renders the
		// Obsidian flavour, anything else (or a root this index does not
		// know) renders plain GFM.
		kind := RootDocs
		if rt, ok := idx.rootByLabel(root); ok {
			kind = rt.Kind
		}
		// A vault page's wikilinks resolve against this same index, from
		// the page's own Doc; an unindexed page has none to resolve from,
		// so its wikilinks render as unresolved.
		var from *Doc
		if found {
			from = &doc
		}
		rendered, err := RenderDocForContext(r.Context(), kind, source, idx, from)
		if err != nil && r.Context().Err() != nil {
			// The client went away before the page was ready: nothing to
			// answer, and nothing went wrong.
			slog.Debug("docs: request ended before its render.", "root", termsafe.SafePathMax(root, 0), "rest", termsafe.SafePathMax(rest, 0), "error", err)
			return
		}
		if err != nil {
			slog.Error("docs: markdown render failed.", "root", termsafe.SafePathMax(root, 0), "rest", termsafe.SafePathMax(rest, 0), "error", err)
			http.Error(w, "render failed", http.StatusInternalServerError)
			return
		}

		switch rendered.Notice {
		case noticeRenderSize, noticeRenderDeadline, noticeRenderBusy:
			slog.Warn("docs: served the document as source text instead of rendering it.", "path", termsafe.SafePathMax(root+"/"+rest, 0), "reason", rendered.Notice, "bytes", len(source))
		}
		renderShell(w, idx, pageContext{
			CurrentRoot: root,
			CurrentRel:  rest,
			DocTitle:    doc.Title,
			Host:        r.Host,
			Outline:     rendered.Outline,
			Words:       rendered.Words,
			Minutes:     rendered.Minutes,
			Content:     template.HTML(rendered.HTML), //nolint:gosec // body is bluemonday-sanitized in render (vault highlight/tag nodes included; wikilink anchors are built from indexed Docs only); the frontmatter/callout additions are built there from html.EscapeString'd fragments and fixed markup only; a document past the markup guard, the render cap or the render deadline is instead html.EscapeString'd source plus fixed markup (sourceTextDoc)
		})
	}
}

// renderCapBytes is the largest document handleDoc renders. It is the index
// scan's cap on purpose: an over-cap document is indexed by title only, so
// rendering it in full would show links and anchors the index knows nothing
// about. The cap bounds memory and the per-request read; it does NOT bound
// render CPU, since the superlinear parse cases sit far below it. The
// markup guard (markupguard.go), the smaller render cap maxRenderBytes and
// the render deadline (renderdeadline.go) bound that.
const renderCapBytes = maxScanBytes

// readDocCapped reads at most renderCapBytes of f, a doc Index.Open opened.
// tooLarge reports that the file holds more than that, in which case source
// is nil.
func readDocCapped(f io.Reader) (source []byte, tooLarge bool, err error) {
	// One byte past the cap detects an over-cap file without reading the rest.
	source, err = io.ReadAll(io.LimitReader(f, renderCapBytes+1))
	if err != nil {
		return nil, false, err
	}
	if len(source) > renderCapBytes {
		return nil, true, nil
	}
	return source, false, nil
}

// tooLargeNoticeHTML is the page body for a document over renderCapBytes.
// docPath is "root/rel" and is escaped here.
func tooLargeNoticeHTML(docPath string) string {
	p := html.EscapeString(docPath)
	return "<p>This document is over " + strconv.Itoa(renderCapBytes>>20) + " MiB, so the reader does not render it.</p>" +
		"<p><code>" + p + "</code></p>" +
		"<p>Read it in a terminal with <code>forgectl docs read " + p + "</code>.</p>"
}

// pageContext is what a request handler fills in before calling
// renderShell; renderShell itself owns turning it (plus the Index) into the
// template's data shape.
type pageContext struct {
	CurrentRoot string
	CurrentRel  string
	DocTitle    string
	Host        string
	Outline     []OutlineItem
	Words       int
	Minutes     int
	Content     template.HTML
	Home        *homeData
}

// shellData is the template's data contract (templates/shell.html.tmpl).
type shellData struct {
	DocTitle string
	Content  template.HTML
	Groups   []sidenavGroup
	// Status-bar + outline furniture (docs-reader-v2). Host comes from the
	// request; DocPath is "root/rel" for the current doc, empty on the index.
	Host     string
	DocPath  string
	DocCount int
	Outline  []OutlineItem
	Words    int
	Minutes  int
	// Home is the landing page's content; nil on every doc page.
	Home *homeData
	// Trust is the current doc's OKF trust signals (trust.go), badged in
	// the status bar; zero on the index.
	Trust trustState
}

// sidenavGroup renders one labeled section of the sidenav. Exactly one of
// Docs (a flat link list — the Recent group) or Tree (a nested .tree--static
// — every per-root group) is populated; the template branches on Tree.
type sidenavGroup struct {
	Root string
	Docs []sidenavLink
	Tree []*treeNode
}

type sidenavLink struct {
	Href       string
	Title      string
	FilterText string
	Current    bool
}

// treeNode is one row of a root's directory tree: a leaf (Leaf non-nil) or a
// directory carrying its children, its descendant-leaf Count, and whether it
// renders expanded (Open — true only on the path to the current doc).
type treeNode struct {
	Name     string
	Count    int
	Open     bool
	Leaf     *sidenavLink
	Children []*treeNode
}

func renderShell(w http.ResponseWriter, idx *Index, ctx pageContext) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	docPath := ""
	if ctx.CurrentRoot != "" {
		docPath = ctx.CurrentRoot + "/" + ctx.CurrentRel
	}
	data := shellData{
		DocTitle: ctx.DocTitle,
		Content:  ctx.Content,
		Groups:   buildGroups(idx, ctx.CurrentRoot, ctx.CurrentRel),
		Host:     ctx.Host,
		DocPath:  docPath,
		DocCount: len(idx.List()),
		Outline:  ctx.Outline,
		Words:    ctx.Words,
		Minutes:  ctx.Minutes,
		Home:     ctx.Home,
	}
	if ctx.CurrentRoot != "" {
		// Read from the index, not the render, so the status bar needs no
		// second frontmatter parse and handleDoc stays untouched.
		if d, ok := idx.Find(ctx.CurrentRoot, ctx.CurrentRel); ok {
			data.Trust = evalTrust(d.Status, d.StaleAfter, trustNow())
		}
	}
	if err := shellTemplate.Execute(w, data); err != nil {
		slog.Error("docs: template execution failed.", "error", err)
	}
}

// buildGroups assembles the sidenav's data: a "Recent" group of the
// most-recently-modified docs across every root, followed by one group per
// root listing its docs alphabetically by RelPath.
func buildGroups(idx *Index, currentRoot, currentRel string) []sidenavGroup {
	var groups []sidenavGroup

	all := idx.List() // already most-recently-modified first
	if n := min(recentCount, len(all)); n > 0 {
		groups = append(groups, sidenavGroup{
			Root: "Recent",
			Docs: toLinks(all[:n], currentRoot, currentRel),
		})
	}

	for _, root := range idx.Roots() {
		var docs []Doc
		for _, d := range all {
			if d.RootLabel == root.Label {
				docs = append(docs, d)
			}
		}
		sort.Slice(docs, func(i, j int) bool { return docs[i].RelPath < docs[j].RelPath })
		groups = append(groups, sidenavGroup{
			Root: root.Label,
			Tree: buildTree(docs, currentRoot, currentRel),
		})
	}

	return groups
}

// buildTree folds a root's sorted docs into a directory tree. Docs arrive
// sorted by RelPath, so siblings come out alphabetical, files and directories
// interleaved — the same order the flat list had, minus the repetition of
// every ancestor directory in every row.
func buildTree(docs []Doc, currentRoot, currentRel string) []*treeNode {
	var top []*treeNode
	// dirs maps a directory's path-so-far (joined segments) to its node, so
	// sibling files landing after a directory's first child still find it.
	dirs := map[string]*treeNode{}

	for _, d := range docs {
		link := toLink(d, currentRoot, currentRel)
		segments := strings.Split(d.RelPath, "/")
		parent := &top
		prefix := ""
		for _, dir := range segments[:len(segments)-1] {
			prefix += dir + "/"
			node, ok := dirs[prefix]
			if !ok {
				node = &treeNode{Name: dir}
				dirs[prefix] = node
				*parent = append(*parent, node)
			}
			node.Count++
			node.Open = node.Open || link.Current
			parent = &node.Children
		}
		leaf := link
		*parent = append(*parent, &treeNode{Name: link.Title, Leaf: &leaf})
	}
	return top
}

func toLinks(docs []Doc, currentRoot, currentRel string) []sidenavLink {
	links := make([]sidenavLink, 0, len(docs))
	for _, d := range docs {
		links = append(links, toLink(d, currentRoot, currentRel))
	}
	return links
}

func toLink(d Doc, currentRoot, currentRel string) sidenavLink {
	return sidenavLink{
		Href:       docHref(d.RootLabel, d.RelPath),
		Title:      d.Title,
		FilterText: strings.ToLower(d.Title + " " + d.RelPath),
		Current:    d.RootLabel == currentRoot && d.RelPath == currentRel,
	}
}

// modifiedLabel shows a time for a doc changed today and a date otherwise, so
// the "Recently changed" rows can be told apart on a busy day.
func modifiedLabel(mod, now time.Time) string {
	mod, now = mod.Local(), now.Local()
	if mod.Year() == now.Year() && mod.YearDay() == now.YearDay() {
		return "today " + mod.Format("15:04")
	}
	return mod.Format("2006-01-02")
}
