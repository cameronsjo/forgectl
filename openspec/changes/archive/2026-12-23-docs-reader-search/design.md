## Context

`Searcher.Search` (`internal/docs/search.go`) already runs rg with a fixed argv (`--no-config`, `--fixed-strings`, `--` before the query), caps each record and stderr, checks every hit against the index, and re-reads each snippet through `Index.Open`. `docs search` is its only caller. The new route is the first place where an HTTP request starts a subprocess.

`docs serve` wraps every route in the Host allowlist, cross-site rejection and, off loopback, the bearer token. The Content-Security-Policy allows `script-src 'self'` only.

## Goals / Non-Goals

Goals: search from the page; land on the right section; bound what a request can cost; reuse the search core unchanged.

Non-goals: qmd in the browser, ranking, regular expressions, paging, highlighting the match.

## Decisions

1. **The route is opt-in for the handler.** `NewHandler` takes a `WithSearch(runner)` option. Without it there is no route. `docs serve` passes it when its runner can stream.
2. **ripgrep only.** The route ignores `search_backend = "qmd"`. qmd searches its own collections through a second runtime, and nothing about it has been reviewed for input from a request.
3. **Only `q` is read.** It goes through `ValidateQuery` (non-empty, at most 1024 bytes, valid UTF-8, no NUL), and a line break is refused too: rg rejects one itself, but only after a process has started for each root. The result limit is a constant (30) and there is no path, root, backend or timeout parameter.
4. **Fetch metadata is checked again, more strictly.** `RejectCrossSite` lets `Sec-Fetch-Site: same-site` through, and every port on `localhost` is the same site, so a page from another local dev server could make this one start processes. The route answers 403 unless the header is absent, `same-origin` or `none`. It also requires `Sec-Fetch-Dest: empty` when that header is present: a document can hold `![](/api/search?q=x)`, the sanitizer keeps it, and the browser calls that image request same-origin, so a page full of them could hold every slot. Browsers send neither header to a plain HTTP non-loopback address, so the route also requires an `X-Forgectl-Search` header, which markup cannot send.
5. **Two searches at a time, five seconds each.** A semaphore holds two slots. A request waits up to one second for a slot, then gets 429 with `Retry-After: 1`. The search runs under a five-second deadline derived from the request context, so a closed tab or a superseded keystroke kills its rg. The slot is released before the response is written, so a slow client holds no slot. rg is single-threaded (`--sort=path`) and runs over one root at a time.
6. **The response has its own shape.** `{"query","results","truncated","partial"}`; a result is `{"root","path","title","line","snippet","heading","href"}`. `SearchResponse.Errors` is not sent: its messages hold rg's stderr, which names absolute paths. `partial` says some doc could not be searched (rg failed on a root, or a match was over the record cap). A root's reason goes to the server log at most once a minute, without the query. Titles are cut at 200 characters and a slug over 256 bytes is dropped with its fragment, since a heading can be as long as its document.
7. **Errors are fixed text.** 400 invalid query, 403, 429, 503 no ripgrep, 504 deadline, 500 otherwise, each `{"error": "<constant>"}`.
8. **Headings come from the index.** The scan records each heading's source line. The nearest one at or above the hit's line gives the slug, and `docHrefFragment` builds the link. A doc edited since the last index can land one section off until live reload catches up.
9. **The page builds results with `textContent` and `createElement` only,** from a served script. Links use the server's `href` only when it starts with `/doc/`. The script waits 250 ms after the last keystroke, needs two characters, and aborts the request it replaces. It ignores the synthetic `input` event live reload fires, so a save does not start one search per open tab.
10. **Responses are `Cache-Control: no-store`** with `Cross-Origin-Resource-Policy: same-origin`, since they hold document text.

## Review

The owner asked for a security review of this design before any code. It is on cameronsjo/forgectl#584, and its four required changes are folded in above.

## Risks / Trade-offs

- A same-user swap during rg's read can still make an indexed doc count as a hit because of outside bytes (documented on `rgArgs`). No outside text is returned.
- Search matches the markdown source, so it can return text the page hides, such as an HTML comment. On a shared bind that reaches anyone with the token. It is documented, not filtered: `docs search` has always answered from the source, and the index does not record what a render hides.
- The query is in the URL. The server does not log request URLs, and the page never navigates to it, so it does not enter browser history.
- A local process that is not a browser can call the route on loopback, as it can already read every page there.
