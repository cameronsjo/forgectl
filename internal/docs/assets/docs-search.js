// Full-text search for the sidenav box, and "/" to reach it.
//
// sidenav-filter.js filters the tree by title as the reader types. This asks
// the server for the text matches and lists them above the tree, each linked
// to the heading it sits under. A served file, like every script here: the
// Content-Security-Policy forbids inline ones.
//
// Everything in a hit is document text, so it is set with textContent and
// never parsed as HTML.
(function () {
  "use strict";

  var DELAY_MS = 250;
  var MIN_CHARS = 2;

  var input = document.querySelector('[data-fc="doc-filter"]');
  var pane = document.querySelector('[data-fc="search-hits"]');
  var status = document.querySelector('[data-fc="search-status"]');
  var list = document.querySelector('[data-fc="search-list"]');
  if (!input || !pane || !status || !list) { return; }

  var timer = 0;
  var inFlight = null;
  var off = false; // this server has no search route

  function show(message, hits) {
    status.textContent = message;
    list.replaceChildren.apply(list, hits || []);
    pane.hidden = message === "";
  }

  function part(cls, text) {
    var span = document.createElement("span");
    span.className = cls;
    span.textContent = text;
    return span;
  }

  function hitRow(hit) {
    // The server builds the link; anything else is not one of ours.
    if (typeof hit.href !== "string" || hit.href.indexOf("/doc/") !== 0) { return null; }
    var a = document.createElement("a");
    a.className = "search-hits__hit";
    a.setAttribute("href", hit.href);
    a.title = hit.root + "/" + hit.path + ":" + hit.line;
    a.append(part("search-hits__title", hit.title), part("search-hits__snippet", hit.snippet));
    var li = document.createElement("li");
    li.append(a);
    return li;
  }

  function summary(body, shown) {
    var text = shown === 0 ? "No text matches"
      : (body.truncated ? "First " : "") + shown + (shown === 1 ? " text match" : " text matches");
    return text + (body.partial ? " (some docs could not be searched)" : "");
  }

  function run(q) {
    var ctl = new AbortController();
    inFlight = ctl;
    fetch("/api/search?q=" + encodeURIComponent(q), {
      cache: "no-store", credentials: "same-origin", signal: ctl.signal,
      // The route wants a header no markup can send, so that a document
      // cannot start a search by naming this URL in an image.
      headers: { "X-Forgectl-Search": "1" }
    }).then(function (res) {
      if (res.status === 404) { off = true; show(""); return; }
      // The Host, cross-site and token checks answer in plain text.
      var answer = res.ok ? res.json() : res.json().catch(function () {
        return { error: "the server answered " + res.status };
      });
      return answer.then(function (body) {
        // A newer query, or a cleared box, owns the pane now.
        if (inFlight !== ctl) { return; }
        if (!res.ok) { show("Text search failed: " + body.error); return; }
        var rows = body.results.map(hitRow).filter(Boolean);
        show(summary(body, rows.length), rows);
      });
    }).catch(function (err) {
      if (inFlight !== ctl || err.name === "AbortError") { return; }
      show("Text search failed: no answer from the server");
    });
  }

  function cancel() {
    clearTimeout(timer);
    if (inFlight) { inFlight.abort(); inFlight = null; }
  }

  input.addEventListener("input", function (e) {
    // reload.js fires its own input event after each swap, to filter the new
    // tree. Searching then would run one search per open tab on every save.
    if (off || !e.isTrusted) { return; }
    cancel();
    var q = input.value.trim();
    if (q.length < MIN_CHARS) { show(""); return; }
    // The hits on screen answer the last query, not this one.
    show("Searching\u2026");
    timer = setTimeout(function () { run(q); }, DELAY_MS);
  });

  // On a narrow screen the sidebar covers the page. A hit in the page that is
  // already open only moves the scroll, so close the sidebar for it.
  list.addEventListener("click", function () {
    var scrim = document.querySelector('[data-fc="drawer-scrim"]');
    if (scrim && getComputedStyle(scrim).display !== "none") { scrim.click(); }
  });

  document.addEventListener("keydown", function (e) {
    if (e.key !== "/" || e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey) { return; }
    var t = e.target;
    if (t instanceof HTMLElement && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName))) { return; }
    e.preventDefault();
    var nav = document.querySelector('[data-fc="docs-nav"]');
    var toggle = document.querySelector('[data-fc="nav-toggle"]');
    if (nav && toggle && (nav.inert || getComputedStyle(nav).display === "none")) { toggle.click(); }
    input.focus();
    input.select();
  });
})();
