/* Artificer · reading-progress helper.
   The .reading-progress bar (artificer-editorial.css) ships the LOOK; this
   ships the one thing CSS cannot do in every engine: turn the scroll position
   into a share of the article. It writes --reading-progress, 0 to 1, on the bar.

   Usage:
     <div class="reading-progress" data-reading-progress="post" aria-hidden="true"></div>
     <article id="post">…</article>
     ArtificerReading.enhance(barEl);
     ArtificerReading.observe(document);   // auto-enhance every [data-reading-progress] (SPA)

   The attribute names the article's id. Left empty, the bar tracks the whole
   page. It reads the PAGE scroll, not a scrolling pane. The bar has no
   transition: it moves with the reader's own scroll, as a scrollbar does, so
   reduced motion has nothing to turn off. enhance() is idempotent and returns
   a cached handle.

   The second job is .prose.focus-dim (ADR 0050). follow() puts
   data-reading-now on the block you are on: the one nearest a line that slides
   down the screen as the page scrolls, or the one you point at or tab into. The
   CSS dims the others, in dark only. Article text changes size with the theme,
   so follow() also holds your place when the theme changes. observe() follows
   every .prose for that reason; only .focus-dim ones dim.
     <div class="prose focus-dim">…</div>
     ArtificerReading.follow(proseEl);     // observe() does this for you too */
(function () {
  'use strict';

  // --- pure: how much has been read? (unit-tested, no DOM) -----------------
  // top and height are the article's box, top measured from the viewport's own
  // top edge. 0 while the article starts at or below that edge, 1 once its end
  // is on screen. An article that fits on one screen has no progress to show.
  function progress(top, height, viewport) {
    var distance = height - viewport;
    if (!(distance > 0)) return 0;
    return Math.min(1, Math.max(0, -top / distance));
  }

  var noop = { update: function () {}, destroy: function () {} };

  function enhance(bar) {
    if (!bar) return noop;
    if (bar.__artificerReading) return bar.__artificerReading;
    var frame = 0;

    // Looked up on every pass: a client-side route change can replace the
    // article under a bar that stays.
    function box() {
      var id = bar.getAttribute('data-reading-progress');
      if (id) {
        var el = document.getElementById(id);
        return el ? el.getBoundingClientRect() : { top: 0, height: 0 };
      }
      // scrollHeight, not the root's box: html { height: 100% } would hide the rest.
      return { top: -window.scrollY, height: document.documentElement.scrollHeight };
    }

    function update() {
      var b = box();
      var share = progress(b.top, b.height, document.documentElement.clientHeight);
      bar.style.setProperty('--reading-progress', String(Math.round(share * 1e4) / 1e4));
    }

    function schedule() {
      if (frame) return;
      frame = window.requestAnimationFrame(function () {
        frame = 0;
        if (bar.isConnected) update();
        else destroy(); // the page dropped the bar: drop its listeners too
      });
    }

    // Images, fonts and opened disclosures change the length without a scroll.
    var ro = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(schedule);

    function destroy() {
      if (frame) window.cancelAnimationFrame(frame);
      frame = 0;
      if (ro) ro.disconnect();
      window.removeEventListener('scroll', schedule);
      window.removeEventListener('resize', schedule);
      delete bar.__artificerReading;
    }

    window.addEventListener('scroll', schedule, { passive: true });
    window.addEventListener('resize', schedule);
    if (ro) ro.observe(document.body);
    update();

    var handle = { update: update, destroy: destroy };
    bar.__artificerReading = handle;
    return handle;
  }

  function readingLine(viewport, scrolled) {
    return viewport * (0.25 + 0.5 * scrolled);
  }

  // --- pure: which block are you on? (unit-tested, no DOM) -----------------
  // boxes are { top, bottom } from the viewport's top edge. The line sits a
  // quarter down at the start of the page and three quarters down at the end,
  // so the first and the last block both get a turn. scrolled is 0 to 1.
  function current(boxes, viewport, scrolled) {
    var line = readingLine(viewport, scrolled);
    var best = -1;
    var least = Infinity;
    boxes.forEach(function (b, i) {
      var gap = b.top > line ? b.top - line : line > b.bottom ? line - b.bottom : 0;
      if (gap < least) {
        least = gap;
        best = i;
      }
    });
    return best;
  }

  function follow(article) {
    if (!article) return noop;
    if (article.__artificerFollow) return article.__artificerFollow;
    var root = document.documentElement;
    var frame = 0;
    var pointed = null; // the block the reader pointed at or tabbed into
    var held = null; // the reading line, and how far through which block it was
    var theme = root.getAttribute('data-theme');

    function mark(block) {
      Array.prototype.forEach.call(article.children, function (el) {
        if (el === block) {
          if (!el.hasAttribute('data-reading-now')) el.setAttribute('data-reading-now', '');
        } else if (el.hasAttribute('data-reading-now')) el.removeAttribute('data-reading-now');
      });
    }

    function update() {
      var blocks = Array.prototype.slice.call(article.children);
      var boxes = blocks.map(function (el) {
        return el.getBoundingClientRect();
      });
      // A heading is never the block you are on: the text under it is.
      var text = blocks.filter(function (el) {
        return !/^H[1-6]$/.test(el.tagName);
      });
      var far = root.scrollHeight - root.clientHeight;
      var scrolled = far > 0 ? Math.min(1, window.scrollY / far) : 0;
      if (pointed && pointed.parentNode !== article) pointed = null;
      mark(pointed || text[current(text.map(function (el) {
        return boxes[blocks.indexOf(el)];
      }), root.clientHeight, scrolled)]);

      // At the top of the page there is no place to hold.
      var at = window.scrollY > 0 ? current(boxes, root.clientHeight, scrolled) : -1;
      held = null;
      if (at >= 0) {
        var line = readingLine(root.clientHeight, scrolled);
        var box = boxes[at];
        var into = Math.min(Math.max(line, box.top), box.bottom);
        held = {
          el: blocks[at],
          share: box.bottom > box.top ? (into - box.top) / (box.bottom - box.top) : 0,
          at: into,
        };
      }
    }

    // Scrolling moves on from the block you pointed at. A block that holds the
    // keyboard focus keeps the light while it is on screen, because tabbing to a
    // link scrolls the page by itself.
    function scrolledOn() {
      if (pointed) {
        var b = pointed.getBoundingClientRect();
        var focused = pointed.contains(document.activeElement);
        if (!focused || b.bottom <= 0 || b.top >= root.clientHeight) pointed = null;
      }
      schedule();
    }

    function schedule() {
      if (frame) return;
      frame = window.requestAnimationFrame(function () {
        frame = 0;
        if (article.isConnected) update();
        else destroy();
      });
    }

    function hold() {
      var now = root.getAttribute('data-theme');
      if (now === theme) return;
      theme = now;
      if (held && held.el.isConnected) {
        // A share of the block, not its top edge: a long paragraph grows above
        // the line you are on as well as below it.
        var box = held.el.getBoundingClientRect();
        var moved = box.top + held.share * (box.bottom - box.top) - held.at;
        if (moved) window.scrollBy({ top: moved, behavior: 'instant' });
      }
      schedule();
    }

    // pointermove, not pointerover: text that scrolls under a still mouse fires
    // the second one, and would fight the scroll for the lit block.
    function point(e) {
      if (e.type === 'pointermove' && e.pointerType === 'touch') return;
      var el = e.target;
      while (el && el.parentNode !== article) el = el.parentNode;
      if (!el) return;
      pointed = el;
      mark(el);
    }

    var ro = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(schedule);
    var mo = typeof MutationObserver === 'undefined' ? null : new MutationObserver(hold);

    function destroy() {
      if (frame) window.cancelAnimationFrame(frame);
      frame = 0;
      if (ro) ro.disconnect();
      if (mo) mo.disconnect();
      window.removeEventListener('scroll', scrolledOn);
      window.removeEventListener('resize', schedule);
      article.removeEventListener('pointermove', point);
      article.removeEventListener('focusin', point);
      mark(null);
      delete article.__artificerFollow;
    }

    window.addEventListener('scroll', scrolledOn, { passive: true });
    window.addEventListener('resize', schedule);
    article.addEventListener('pointermove', point, { passive: true });
    article.addEventListener('focusin', point);
    if (ro) ro.observe(document.body);
    if (mo) mo.observe(root, { attributes: true, attributeFilter: ['data-theme'] });
    update();

    var handle = { update: update, destroy: destroy };
    article.__artificerFollow = handle;
    return handle;
  }

  // Auto-enhance every [data-reading-progress] and .prose now and on
  // insert (SPA lifecycle, matching ArtificerLog.observe). Returns a disconnect fn.
  function observe(root) {
    root = root || (typeof document !== 'undefined' ? document : null);
    if (!root) return function () {};
    function enhanceIn(scope) {
      if (scope.matches && scope.matches('[data-reading-progress]')) enhance(scope);
      if (scope.matches && scope.matches('.prose')) follow(scope);
      if (scope.querySelectorAll) {
        Array.prototype.forEach.call(scope.querySelectorAll('[data-reading-progress]'), function (el) {
          enhance(el);
        });
        Array.prototype.forEach.call(scope.querySelectorAll('.prose'), function (el) {
          follow(el);
        });
      }
    }
    enhanceIn(root);
    if (typeof MutationObserver === 'undefined') return function () {};
    var mo = new MutationObserver(function (muts) {
      muts.forEach(function (m) {
        Array.prototype.forEach.call(m.addedNodes || [], function (n) {
          if (n.nodeType === 1) enhanceIn(n);
        });
      });
    });
    mo.observe(root === document ? document.documentElement : root, { childList: true, subtree: true });
    return function () {
      mo.disconnect();
    };
  }

  var api = { enhance: enhance, observe: observe, follow: follow, progress: progress, current: current };
  if (typeof window !== 'undefined') window.ArtificerReading = api;
  else if (typeof globalThis !== 'undefined') globalThis.ArtificerReading = api;
})();
