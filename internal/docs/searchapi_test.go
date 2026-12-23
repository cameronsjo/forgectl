package docs

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	forgexec "github.com/cameronsjo/forgectl/internal/exec"
)

// searchGet asks h for query q with the given extra headers.
func searchGet(t *testing.T, h http.Handler, q string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, searchPath+"?q="+url.QueryEscape(q), nil)
	req.Header.Set(searchHeader, "1")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func searchHandler(idx *Index, rg forgexec.StreamingRunner) http.Handler {
	return NewHandler(NewStore(idx), nil, WithSearch(Searcher{Runner: rg, LookPath: fakeLookPath, Backend: SearchBackendQMD}))
}

func decodeSearch(t *testing.T, rec *httptest.ResponseRecorder) searchAPIResponse {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	var resp searchAPIResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
	return resp
}

// TestSearchAPI_RealRg drives the route through the real rg: a hit links to
// the heading above it, and nothing outside the root is reachable.
func TestSearchAPI_RealRg(t *testing.T) {
	requireRg(t)
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "out.md"), "# Out\n\nneedle outside\n")
	idx := searchRootWith(t, map[string]string{
		"a b.md":              "---\ntitle: x\n---\n\nneedle early\n\n# Top\n\n## Step One\n\nfiller\nneedle here\n\n## Later\n",
		"node_modules/dep.md": "# Dep\n\nneedle vendored\n",
	})
	root := idx.Roots()[0]
	if err := os.Symlink(filepath.Join(outside, "out.md"), filepath.Join(root.Path, "link.md")); err != nil {
		t.Logf("no symlink case here: %v", err)
	}
	h := NewHandler(NewStore(idx), nil, WithSearch(Searcher{Runner: forgexec.OSRunner{}}))

	resp := decodeSearch(t, searchGet(t, h, "NEEDLE", nil))
	if len(resp.Results) != 2 || resp.Truncated || resp.Partial || resp.Query != "NEEDLE" {
		t.Fatalf("response = %+v", resp)
	}
	base := "/doc/" + url.PathEscape(root.Label) + "/a%20b.md"
	early, here := resp.Results[0], resp.Results[1]
	if early.Heading != "" || early.Href != base || early.Line != 5 {
		t.Errorf("hit above every heading = %+v", early)
	}
	if here.Heading != "step-one" || here.Href != base+"#step-one" || here.Line != 12 || here.Snippet != "needle here" {
		t.Errorf("hit under a heading = %+v", here)
	}
}

// TestSearchAPI_RefusesOtherCallers: only a script on the reader's own page,
// or a client that is not a browser, may start an rg.
func TestSearchAPI_RefusesOtherCallers(t *testing.T) {
	idx, _ := searchRoot(t, "a.md")
	cases := []struct {
		name, site, dest string
		want             int
	}{
		{"not a browser", "", "", http.StatusOK},
		{"own page", "same-origin", "empty", http.StatusOK},
		{"another localhost port", "same-site", "empty", http.StatusForbidden},
		{"cross-site", "cross-site", "empty", http.StatusForbidden},
		{"unknown site value", "bogus", "empty", http.StatusForbidden},
		{"image in a document", "same-origin", "image", http.StatusForbidden},
		{"link in a document", "same-origin", "document", http.StatusForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rg := &fakeRg{}
			headers := map[string]string{}
			if c.site != "" {
				headers["Sec-Fetch-Site"] = c.site
			}
			if c.dest != "" {
				headers["Sec-Fetch-Dest"] = c.dest
			}
			rec := searchGet(t, searchHandler(idx, rg), "x", headers)
			if rec.Code != c.want {
				t.Errorf("status = %d, want %d", rec.Code, c.want)
			}
			if started := len(rg.calls) > 0; started != (c.want == http.StatusOK) {
				t.Errorf("rg started = %v", started)
			}
		})
	}
}

// TestSearchAPI_RequiresItsHeader: on a plain HTTP non-loopback bind the
// browser sends no Sec-Fetch headers, so an image in a document looks like
// curl. The header is what tells them apart.
func TestSearchAPI_RequiresItsHeader(t *testing.T) {
	idx, _ := searchRoot(t, "a.md")
	rg := &fakeRg{}
	if rec := searchGet(t, searchHandler(idx, rg), "x", map[string]string{searchHeader: ""}); rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rec.Code)
	}
	if len(rg.calls) != 0 {
		t.Error("rg started")
	}
}

// TestSearchAPI_FullDocIsTruncated: rg stops at maxHitsPerDoc lines in one
// doc without saying so, and the response must not claim that is all.
func TestSearchAPI_FullDocIsTruncated(t *testing.T) {
	requireRg(t)
	for lines, want := range map[int]bool{maxHitsPerDoc - 1: false, maxHitsPerDoc + 3: true} {
		idx := searchRootWith(t, map[string]string{"a.md": "# A\n" + strings.Repeat("needle\n", lines)})
		h := NewHandler(NewStore(idx), nil, WithSearch(Searcher{Runner: forgexec.OSRunner{}}))
		if resp := decodeSearch(t, searchGet(t, h, "needle", nil)); resp.Truncated != want {
			t.Errorf("%d lines: truncated = %v, want %v", lines, resp.Truncated, want)
		}
	}
}

// deadlineRecorder records the write deadline a handler sets.
type deadlineRecorder struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (d *deadlineRecorder) SetWriteDeadline(t time.Time) error { d.deadline = t; return nil }

func TestSearchAPI_SetsWriteDeadline(t *testing.T) {
	rec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	writeSearchJSON(rec, http.StatusOK, searchAPIError{"x"})
	if left := time.Until(rec.deadline); left <= 0 || left > searchAPIWriteDeadline {
		t.Errorf("write deadline is %s away", left)
	}
}

func TestSearchAPI_LongPathIsCutOnlyForDisplay(t *testing.T) {
	path := strings.Repeat("d/", searchAPIPathRunes) + "a.md"
	out := buildSearchResponse(&Index{}, SearchResponse{Results: []SearchResult{{Root: "r", Path: path}}})
	if h := out.Results[0]; len(h.Path) > searchAPIPathRunes+len("…") || h.Href != "/doc/r/"+path {
		t.Errorf("path %d bytes, href %d bytes", len(h.Path), len(h.Href))
	}
}

// TestSearchAPI_PartialIsLoggedOncePerInterval: an unreadable directory would
// otherwise log a line for every query.
func TestSearchAPI_PartialIsLoggedOncePerInterval(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	a := &searchAPI{}
	resp := SearchResponse{Errors: []SearchError{{Root: "r", Message: "m"}}}
	a.logPartial(resp)
	a.logPartial(resp)
	if n := strings.Count(buf.String(), "fully searched"); n != 1 {
		t.Errorf("logged %d times", n)
	}
	a.loggedAt = time.Now().Add(-searchAPILogEvery)
	a.logPartial(resp)
	if n := strings.Count(buf.String(), "fully searched"); n != 2 {
		t.Errorf("after the interval: logged %d times", n)
	}
}

func TestSearchAPI_InvalidQueryStartsNothing(t *testing.T) {
	idx, _ := searchRoot(t, "a.md")
	rg := &fakeRg{}
	h := searchHandler(idx, rg)
	for _, q := range []string{"", "  ", "a\nb", "a\rb", "a\x00b", "\xff", strings.Repeat("x", maxQueryBytes+1)} {
		if rec := searchGet(t, h, q, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%.20q: status = %d, want 400", q, rec.Code)
		}
	}
	if len(rg.calls) != 0 {
		t.Errorf("rg ran %d times", len(rg.calls))
	}
}

// TestSearchAPI_QueryIsNeverAFlag: the query follows "--", and the route uses
// rg even when the Searcher it was given asks for qmd.
func TestSearchAPI_QueryIsNeverAFlag(t *testing.T) {
	idx, _ := searchRoot(t, "a.md")
	rg := &fakeRg{}
	decodeSearch(t, searchGet(t, searchHandler(idx, rg), "--pre=sh", nil))
	if len(rg.calls) != 1 {
		t.Fatalf("calls = %v", rg.calls)
	}
	argv := rg.calls[0]
	if argv[0] != "--no-config" || argv[len(argv)-3] != "--" || argv[len(argv)-2] != "--pre=sh" {
		t.Errorf("argv = %q", argv)
	}
}

// blockingRg holds every search until its context ends or release closes.
type blockingRg struct {
	started chan struct{}
	release chan struct{}
}

func (b *blockingRg) RunStreaming(ctx context.Context, _ io.Reader, _, _ io.Writer, _ string, _ ...string) error {
	b.started <- struct{}{}
	select {
	case <-ctx.Done():
		return &forgexec.CommandError{Name: "rg", ExitCode: -1, Err: ctx.Err()}
	case <-b.release:
		return nil
	}
}

// TestSearchAPI_CapsConcurrentSearches: with every slot taken another request
// gets 429 and starts nothing, and a freed slot is usable again.
func TestSearchAPI_CapsConcurrentSearches(t *testing.T) {
	idx, _ := searchRoot(t, "a.md")
	rg := &blockingRg{started: make(chan struct{}, 10), release: make(chan struct{})}
	var o handlerOptions
	WithSearch(Searcher{Runner: rg, LookPath: fakeLookPath})(&o)
	o.search.wait = 10 * time.Millisecond
	h := o.search.handler(NewStore(idx))

	done := make(chan int, searchAPISlots)
	for range searchAPISlots {
		go func() { done <- searchGet(t, h, "x", nil).Code }()
		<-rg.started
	}
	rec := searchGet(t, h, "x", nil)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Errorf("status = %d, Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
	if len(rg.started) != 0 {
		t.Error("a search ran past the cap")
	}
	close(rg.release)
	for range searchAPISlots {
		if code := <-done; code != http.StatusOK {
			t.Errorf("held search = %d", code)
		}
	}
	if rec := searchGet(t, h, "x", nil); rec.Code != http.StatusOK {
		t.Errorf("after release: status = %d", rec.Code)
	}
}

// TestSearchAPI_DeadlineAndCancel: a slow search is a 504, one whose client
// left writes nothing, and both give their slot back.
func TestSearchAPI_DeadlineAndCancel(t *testing.T) {
	idx, _ := searchRoot(t, "a.md")
	rg := &blockingRg{started: make(chan struct{}, 10), release: make(chan struct{})}
	var o handlerOptions
	WithSearch(Searcher{Runner: rg, LookPath: fakeLookPath})(&o)
	o.search.deadline = 10 * time.Millisecond
	h := o.search.handler(NewStore(idx))
	if rec := searchGet(t, h, "x", nil); rec.Code != http.StatusGatewayTimeout {
		t.Errorf("status = %d, want 504", rec.Code)
	}

	o.search.deadline = time.Minute
	ctx, cancel := context.WithCancel(t.Context())
	<-rg.started
	go func() { <-rg.started; cancel() }()
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, searchPath+"?q=x", nil)
	req.Header.Set(searchHeader, "1")
	h.ServeHTTP(rec, req)
	if rec.Body.Len() != 0 {
		t.Errorf("cancelled request got %s", rec.Body)
	}
	if len(o.search.slots) != 0 {
		t.Errorf("%d slots still held", len(o.search.slots))
	}
}

// TestSearchAPI_FailuresNamePathsOnlyInTheLog: rg's stderr names absolute
// paths, so a client learns only that the search was partial.
func TestSearchAPI_FailuresNamePathsOnlyInTheLog(t *testing.T) {
	idx, dir := searchRoot(t, "a.md")
	rg := &fakeRg{write: rgFails("rg: "+dir+"/locked.md: Permission denied\n", matchRecord(t, filepath.Join(dir, "a.md"), "body\n", 0))}
	rec := searchGet(t, searchHandler(idx, rg), "body", nil)
	resp := decodeSearch(t, rec)
	if !resp.Partial || len(resp.Results) != 1 {
		t.Errorf("response = %+v", resp)
	}
	if strings.Contains(rec.Body.String(), dir) || strings.Contains(rec.Body.String(), "denied") {
		t.Errorf("response discloses the failure: %s", rec.Body)
	}
}

func TestSearchAPI_OversizedRecordIsPartial(t *testing.T) {
	idx, _ := searchRoot(t, "a.md")
	rg := &fakeRg{write: writeAll(strings.Repeat("x", maxRgRecordBytes+1) + "\n")}
	if resp := decodeSearch(t, searchGet(t, searchHandler(idx, rg), "x", nil)); !resp.Partial {
		t.Errorf("response = %+v, want partial", resp)
	}
}

func TestSearchAPI_NoRipgrep(t *testing.T) {
	idx, _ := searchRoot(t, "a.md")
	h := NewHandler(NewStore(idx), nil, WithSearch(Searcher{
		Runner:   &fakeRg{},
		LookPath: func(string) (string, error) { return "", fmt.Errorf("nope") },
	}))
	if rec := searchGet(t, h, "x", nil); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", rec.Code)
	}
}

// TestSearchAPI_ResponseIsBounded: a doc chooses its title and headings, up
// to the scan cap, and a full response of them must still be small.
func TestSearchAPI_ResponseIsBounded(t *testing.T) {
	long := strings.Repeat("heading ", 100_000)
	files := map[string]string{}
	for i := range 6 {
		files[fmt.Sprintf("d%d.md", i)] = "# " + long + "\n" + strings.Repeat("needle "+strings.Repeat("<", 400)+"\n", 5)
	}
	idx := searchRootWith(t, files)
	var records []string
	for i := range 6 {
		for range 5 {
			records = append(records, matchRecord(t, filepath.Join(idx.Roots()[0].Path, fmt.Sprintf("d%d.md", i)), "needle\n", 0))
		}
	}
	for i := range records {
		records[i] = strings.Replace(records[i], `"line_number":2`, fmt.Sprintf(`"line_number":%d`, 2+i%5), 1)
	}
	rec := searchGet(t, searchHandler(idx, &fakeRg{write: writeAll(records...)}), "needle", nil)
	resp := decodeSearch(t, rec)
	if len(resp.Results) != searchAPILimit {
		t.Fatalf("results = %d, want %d", len(resp.Results), searchAPILimit)
	}
	if rec.Body.Len() > 128<<10 {
		t.Errorf("response is %d bytes", rec.Body.Len())
	}
	if h := resp.Results[0]; h.Heading != "" || strings.Contains(h.Href, "#") || !strings.HasSuffix(h.Title, "…") {
		t.Errorf("over-long heading: heading %d bytes, href %.80s, title %.20s", len(h.Heading), h.Href, h.Title)
	}
}

func TestSearchAPI_OffWithoutOptionAndHeaders(t *testing.T) {
	idx, _ := searchRoot(t, "a.md")
	if rec := searchGet(t, testHandler(idx), "x", nil); rec.Code != http.StatusNotFound {
		t.Errorf("without WithSearch: status = %d, want 404", rec.Code)
	}
	hdr := searchGet(t, searchHandler(idx, &fakeRg{}), "x", nil).Header()
	for k, want := range map[string]string{
		"Cache-Control":                "no-store",
		"Cross-Origin-Resource-Policy": "same-origin",
		"Content-Security-Policy":      contentSecurityPolicy,
		"X-Content-Type-Options":       "nosniff",
	} {
		if got := hdr.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
}

func TestScanDoc_HeadingLines(t *testing.T) {
	const src = "---\na: b\n---\n# One\n\ntext\n\nTwo\n---\n\n> ## Three\n\n##\n"
	for _, kind := range []RootKind{RootDocs, RootVault} {
		meta, err := scanDocFrom(kind, strings.NewReader(src), "x.md")
		if err != nil {
			t.Fatal(err)
		}
		var got []int
		for _, h := range meta.Headings {
			got = append(got, h.Line)
		}
		if fmt.Sprint(got) != "[4 8 11 0]" {
			t.Errorf("%v: heading lines = %v, want [4 8 11 0]", kind, got)
		}
	}
}

func TestCapRunes(t *testing.T) {
	for in, want := range map[string]string{"abc": "abc", "abcd": "ab…", "ééé": "ééé", "éééé": "éé…"} {
		if got := capRunes(in, 3); got != want {
			t.Errorf("capRunes(%q) = %q, want %q", in, got, want)
		}
	}
}
