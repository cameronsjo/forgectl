/* Artificer · log-tail helper.
   The .log primitive ships the LOOK; this ships the behavior CSS cannot: the
   view follows the newest line until the reader scrolls up, then holds still
   and counts what arrived ("3 new lines"). Scrolling back to the end, or
   pressing that button, follows again.

   Usage:
     <div class="log" data-log>
       <div class="log__body" role="log" aria-label="Worker log" tabindex="0">
         <div class="log__line">…</div>
       </div>
       <button class="btn btn--secondary log__new" type="button" hidden></button>
     </div>
     ArtificerLog.enhance(logEl, { onFollowChange(following){…} });
     ArtificerLog.observe(document);   // auto-enhance every [data-log] (SPA)

   Mechanics ONLY: the consumer appends .log__line elements to .log__body, one
   element per line, and owns trimming old ones. role="log" announces every
   line; put aria-live="off" on the body of a chatty stream. enhance() is
   idempotent and returns a cached handle. */
(function () {
  'use strict';

  // Fractional scroll offsets (zoom, HiDPI) stop short of the exact end. Any
  // more slack and a small scroll up cannot escape a fast stream.
  var SLACK = 1;

  // --- pure: is the view at the end? (unit-tested, no DOM) -----------------
  function atEnd(scrollTop, scrollHeight, clientHeight) {
    return scrollHeight - scrollTop - clientHeight <= SLACK;
  }

  // --- pure: the button's text (unit-tested, no DOM) -----------------------
  function newLinesLabel(count) {
    return count === 1 ? '1 new line' : count + ' new lines';
  }

  var noop = {
    follow: function () {},
    isFollowing: function () { return false; },
    destroy: function () {},
  };

  function enhance(logEl, opts) {
    opts = opts || {};
    if (!logEl) return noop;
    if (logEl.__artificerLog) return logEl.__artificerLog;
    var body = logEl.querySelector('.log__body');
    if (!body) return noop;
    var button = logEl.querySelector('.log__new');
    var following = true;
    var unseen = 0;

    function render() {
      if (!button) return;
      if (unseen > 0) button.textContent = newLinesLabel(unseen);
      button.hidden = unseen === 0;
    }

    function setFollowing(next) {
      if (next) unseen = 0;
      var changed = next !== following;
      following = next;
      render();
      if (changed && typeof opts.onFollowChange === 'function') opts.onFollowChange(next);
    }

    function toEnd() {
      body.scrollTop = body.scrollHeight;
    }

    function follow() {
      toEnd();
      setFollowing(true);
    }

    function onScroll() {
      setFollowing(atEnd(body.scrollTop, body.scrollHeight, body.clientHeight));
    }

    function onClick() {
      // The button hides itself, so hand focus to the log first.
      body.focus({ preventScroll: true });
      follow();
    }

    var mo = new MutationObserver(function (muts) {
      var added = 0;
      var removed = false;
      muts.forEach(function (m) {
        if (m.removedNodes.length) removed = true;
        Array.prototype.forEach.call(m.addedNodes, function (n) {
          if (n.nodeType === 1) added++;
        });
      });
      if (following) {
        toEnd();
      } else if (removed && body.scrollHeight <= body.clientHeight) {
        follow(); // cleared for a new run: nothing is left to scroll back to
      } else if (added) {
        unseen += added;
        render();
      }
    });

    // A log shown after being hidden, or re-wrapped at a new width, is no longer
    // at the end though nobody scrolled. This runs before the scroll event does.
    var ro = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(function () {
      if (following) toEnd();
    });

    mo.observe(body, { childList: true });
    if (ro) ro.observe(body);
    body.addEventListener('scroll', onScroll, { passive: true });
    if (button) button.addEventListener('click', onClick);
    toEnd();
    render();

    var handle = {
      follow: follow,
      isFollowing: function () { return following; },
      destroy: function () {
        mo.disconnect();
        if (ro) ro.disconnect();
        body.removeEventListener('scroll', onScroll);
        if (button) button.removeEventListener('click', onClick);
        delete logEl.__artificerLog;
      },
    };
    logEl.__artificerLog = handle;
    return handle;
  }

  // Auto-enhance every [data-log] now and on insert (SPA lifecycle, matching
  // ArtificerTree.observe). Returns a disconnect fn.
  function observe(root) {
    root = root || (typeof document !== 'undefined' ? document : null);
    if (!root) return function () {};
    function enhanceIn(scope) {
      if (scope.matches && scope.matches('[data-log]')) enhance(scope);
      if (scope.querySelectorAll) {
        Array.prototype.forEach.call(scope.querySelectorAll('[data-log]'), function (el) {
          enhance(el);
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
    mo.observe(root === document ? document.body : root, { childList: true, subtree: true });
    return function () {
      mo.disconnect();
    };
  }

  var api = { enhance: enhance, observe: observe, atEnd: atEnd, newLinesLabel: newLinesLabel };
  if (typeof window !== 'undefined') window.ArtificerLog = api;
  else if (typeof globalThis !== 'undefined') globalThis.ArtificerLog = api;
})();
