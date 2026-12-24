package docs

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cameronsjo/forgectl/internal/termsafe"
)

// searchPath answers the page's full-text queries. assets/docs-search.js
// names it too.
const searchPath = "/api/search"

// searchHeader must be on every request to searchPath, with any value. A
// script can set it; an <img>, a link or a form in a document cannot, and
// from another origin it needs a CORS preflight this server never grants.
const searchHeader = "X-Forgectl-Search"

// Bounds on what one request to searchPath, and all of them together, can
// cost. It is the only route that starts a process, so none of these is
// something a request can change.
const (
	// searchAPILimit is how many hits one response holds.
	searchAPILimit = 30
	// searchAPISlots is how many searches run at once, across all clients.
	// Each runs one single-threaded rg at a time.
	searchAPISlots = 2
	// searchAPIWait is how long a request waits for a slot before 429.
	searchAPIWait = time.Second
	// searchAPIDeadline bounds one search, every root included.
	searchAPIDeadline = 5 * time.Second
	// searchAPIWriteDeadline bounds sending the response, so a client that
	// stops reading does not hold it in memory. net/http clears it before
	// the connection's next request.
	searchAPIWriteDeadline = 10 * time.Second
	// searchAPITitleRunes caps a hit's title: a heading can be as long as
	// the document (maxScanBytes).
	searchAPITitleRunes = 200
	// searchAPIHeadingBytes caps a heading slug. A longer one is dropped,
	// since a cut one names no anchor, and the link opens the doc's top.
	searchAPIHeadingBytes = 256
	// searchAPIPathRunes caps a hit's display path. The link keeps all of it.
	searchAPIPathRunes = 512
	// searchAPILogEvery spaces the warnings about a root rg cannot fully
	// search, which every query would otherwise repeat.
	searchAPILogEvery = time.Minute
)

// searchAPIResponse is the body of a 200 from searchPath. It is not
// SearchResponse: that one's Errors quote rg's stderr, which names absolute
// paths, and those are never sent to a client (Doc.AbsPath).
type searchAPIResponse struct {
	Query   string         `json:"query"`
	Results []searchAPIHit `json:"results"`
	// Truncated is true when there may be more hits: past the limit, or in a
	// doc that reached maxHitsPerDoc.
	Truncated bool `json:"truncated"`
	// Partial is true when rg failed on a root or a match was too long to
	// read. A doc over rg's size limit is skipped without a word from rg, so
	// it does not set this.
	Partial bool `json:"partial"`
}

// searchAPIHit is a SearchResult plus where it is on the page. Heading is
// the id of the nearest heading at or above the hit, or "".
type searchAPIHit struct {
	SearchResult
	Heading string `json:"heading"`
	Href    string `json:"href"`
}

type searchAPIError struct {
	Error string `json:"error"`
}

// HandlerOption configures an optional part of NewHandler.
type HandlerOption func(*handlerOptions)

type handlerOptions struct {
	search *searchAPI
}

// WithSearch adds the full-text search route. It always runs ripgrep, and
// only through s's Runner and LookPath: qmd searches its own collections with
// its own runtime, and has not been reviewed for a query from a request. The
// caller's middleware (Host, cross-site, token) covers this route like every
// other.
func WithSearch(s Searcher) HandlerOption {
	s.Backend = SearchBackendRipgrep
	return func(o *handlerOptions) {
		o.search = &searchAPI{
			searcher: s,
			slots:    make(chan struct{}, searchAPISlots),
			wait:     searchAPIWait,
			deadline: searchAPIDeadline,
		}
	}
}

// searchAPI is the state the route's requests share.
type searchAPI struct {
	searcher Searcher
	slots    chan struct{}
	wait     time.Duration
	deadline time.Duration

	logMu    sync.Mutex
	loggedAt time.Time
}

func (a *searchAPI) handler(store *Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store") // it holds document text
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		if !scriptedSameOrigin(r) {
			writeSearchJSON(w, http.StatusForbidden, searchAPIError{"search answers only the reader's own page"})
			return
		}
		q := r.URL.Query().Get("q")
		// rg refuses a line break too, but only once it is running, once
		// per root.
		if ValidateQuery(q) != nil || strings.ContainsAny(q, "\r\n") {
			writeSearchJSON(w, http.StatusBadRequest, searchAPIError{"invalid query"})
			return
		}
		if !a.acquire(r.Context()) {
			if r.Context().Err() != nil {
				return // the client gave up waiting
			}
			w.Header().Set("Retry-After", "1")
			writeSearchJSON(w, http.StatusTooManyRequests, searchAPIError{"too many searches at once"})
			return
		}
		// One index for the whole request, as in handleDoc.
		idx := store.Current()
		resp, err := a.search(r.Context(), idx, q)
		switch {
		case err == nil:
			a.logPartial(resp)
			writeSearchJSON(w, http.StatusOK, buildSearchResponse(idx, resp))
		case r.Context().Err() != nil:
			// A closed tab, or a keystroke that replaced this query.
			slog.Debug("docs: search request ended before its answer.")
		case errors.Is(err, context.DeadlineExceeded):
			writeSearchJSON(w, http.StatusGatewayTimeout, searchAPIError{"search took too long"})
		case errors.Is(err, ErrNoSearchBackend):
			writeSearchJSON(w, http.StatusServiceUnavailable, searchAPIError{"full-text search needs ripgrep (rg) on PATH"})
		default:
			slog.Error("docs: search failed.", "error", termsafe.Error(err))
			writeSearchJSON(w, http.StatusInternalServerError, searchAPIError{"search failed"})
		}
	}
}

// scriptedSameOrigin reports whether r is a script's fetch from this
// server's own page, as far as the browser says. It is stricter than
// httpsrv.RejectCrossSite in two ways, because this route starts a process:
//
//   - Sec-Fetch-Site "same-site" is refused. Every port on localhost is one
//     site, so another local dev server's page would pass.
//   - Sec-Fetch-Dest must be "empty". A document can hold
//     ![](/api/search?q=x), and the browser calls that image request
//     same-origin.
//
// A browser sends neither header to a plain HTTP non-loopback address, so
// searchHeader is required as well: it is what holds there.
func scriptedSameOrigin(r *http.Request) bool {
	if r.Header.Get(searchHeader) == "" {
		return false
	}
	switch strings.ToLower(r.Header.Get("Sec-Fetch-Site")) {
	case "", "same-origin", "none":
	default:
		return false
	}
	switch strings.ToLower(r.Header.Get("Sec-Fetch-Dest")) {
	case "", "empty":
		return true
	}
	return false
}

// acquire takes a search slot, or reports false once ctx is done or a.wait
// has passed.
func (a *searchAPI) acquire(ctx context.Context) bool {
	timer := time.NewTimer(a.wait)
	defer timer.Stop()
	select {
	case a.slots <- struct{}{}:
		return true
	case <-ctx.Done():
	case <-timer.C:
	}
	return false
}

// search runs q under the deadline and gives back the slot acquire took. The
// slot is free before anything is written to the client, so a slow one
// cannot hold it.
func (a *searchAPI) search(ctx context.Context, idx *Index, q string) (SearchResponse, error) {
	defer func() { <-a.slots }()
	ctx, cancel := context.WithTimeout(ctx, a.deadline)
	defer cancel()
	return a.searcher.Search(ctx, idx, q, searchAPILimit)
}

// logPartial records why a search was partial, at most once per
// searchAPILogEvery. The query is left out.
func (a *searchAPI) logPartial(resp SearchResponse) {
	if len(resp.Errors) == 0 {
		return
	}
	a.logMu.Lock()
	defer a.logMu.Unlock()
	if time.Since(a.loggedAt) < searchAPILogEvery {
		return
	}
	a.loggedAt = time.Now()
	first := resp.Errors[0]
	slog.Warn("docs: a root could not be fully searched.", "root", termsafe.SafePathMax(first.Root, 0), "reason", first.Message, "roots", len(resp.Errors))
}

func buildSearchResponse(idx *Index, resp SearchResponse) searchAPIResponse {
	out := searchAPIResponse{
		Query:     resp.Query,
		Results:   make([]searchAPIHit, 0, len(resp.Results)),
		Truncated: resp.Truncated,
		Partial:   len(resp.Errors) > 0 || resp.oversized > 0,
	}
	// One pass over the index for every hit's headings: Index.Find would
	// scan it, and clone the doc, once per hit.
	headings := make(map[searchKey][]Heading, len(resp.Results))
	for _, h := range resp.Results {
		headings[searchKey{root: h.Root, rel: h.Path}] = nil
	}
	for i := range idx.docs {
		key := searchKey{root: idx.docs[i].RootLabel, rel: idx.docs[i].RelPath}
		if _, wanted := headings[key]; wanted {
			headings[key] = idx.docs[i].Headings
		}
	}
	perDoc := make(map[searchKey]int, len(headings))
	for _, h := range resp.Results {
		key := searchKey{root: h.Root, rel: h.Path}
		if perDoc[key]++; perDoc[key] >= maxHitsPerDoc {
			out.Truncated = true
		}
		slug := nearestHeading(headings[key], h.Line)
		if len(slug) > searchAPIHeadingBytes {
			slug = ""
		}
		href := docHrefFragment(h.Root, h.Path, slug)
		h.Title = capRunes(h.Title, searchAPITitleRunes)
		h.Path = capRunes(h.Path, searchAPIPathRunes)
		out.Results = append(out.Results, searchAPIHit{SearchResult: h, Heading: slug, Href: href})
	}
	return out
}

// nearestHeading returns the slug of the last heading at or above line, or
// "" when there is none. A heading whose line is not known is passed over.
func nearestHeading(headings []Heading, line int) string {
	for _, h := range slices.Backward(headings) {
		if h.Line > 0 && h.Line <= line {
			return h.Slug
		}
	}
	return ""
}

// capRunes cuts s to maxRunes runes, the last one an ellipsis when it cut.
func capRunes(s string, maxRunes int) string {
	if len(s) <= maxRunes {
		return s
	}
	n := 0
	cut := 0
	for i := range s {
		if n == maxRunes-1 {
			cut = i
		}
		if n == maxRunes {
			return s[:cut] + "…"
		}
		n++
	}
	return s
}

// writeSearchJSON writes v. The encoder escapes control and bidi characters,
// as in handleLocate: someone reading this with curl reads it in a terminal.
func writeSearchJSON(w http.ResponseWriter, status int, v any) {
	// A recorder or a wrapper without deadlines still gets its response.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(searchAPIWriteDeadline))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := termsafe.JSONEncoder(w).Encode(v); err != nil {
		slog.Debug("docs: encoding search response failed.", "error", err)
	}
}
