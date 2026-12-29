/* Artificer · copy-command helper.
   The .cmd-row primitive ships the LOOK; this ships the clipboard write and
   the report. The status names what was copied, so a reader who pressed the
   wrong row finds out before pasting.

   Usage:
     <div class="cmd-row" data-copy-row>
       <code class="cmd-row__text">npm run deploy</code>
       <button class="btn btn--secondary" type="button">Copy</button>
       <span class="cmd-row__status" role="status"></span>
     </div>
     ArtificerCopy.enhance(rowEl, { onCopy(text){…}, onError(err){…} });
     ArtificerCopy.observe(document);   // auto-enhance every [data-copy-row] (SPA)

   The text is read at click time and trimmed: a trailing newline would run the
   command on paste. When the clipboard is refused or missing (plain http), the
   command is selected instead and the status says to copy it by hand.
   enhance() is idempotent and returns a cached handle. */
(function () {
  'use strict';

  var MAX = 40;

  // --- pure: the status line (unit-tested, no DOM) -------------------------
  function copiedLabel(text) {
    var line = text.replace(/\s+/g, ' ');
    var chars = Array.from(line);
    return 'Copied: ' + (chars.length > MAX ? chars.slice(0, MAX - 1).join('') + '…' : line);
  }

  var FAILED = 'Not copied: clipboard blocked. The command is selected; copy it by hand.';
  var noop = { copy: function () { return Promise.resolve(false); }, destroy: function () {} };

  function enhance(row, opts) {
    opts = opts || {};
    if (!row) return noop;
    if (row.__artificerCopy) return row.__artificerCopy;
    var button = row.querySelector('button');
    if (!button || !row.querySelector('.cmd-row__text')) return noop;

    function report(message) {
      var status = row.querySelector('.cmd-row__status');
      if (status) status.textContent = message;
    }

    function selectText(source) {
      var range = document.createRange();
      range.selectNodeContents(source);
      var selection = window.getSelection();
      selection.removeAllRanges();
      selection.addRange(range);
    }

    // An .icon-swap in the button shows its second icon for 2 seconds.
    var swapTimer = 0;
    function swapIcon() {
      var icon = button.querySelector('.icon-swap');
      if (!icon) return;
      clearTimeout(swapTimer);
      icon.classList.add('is-swapped');
      swapTimer = setTimeout(function () { icon.classList.remove('is-swapped'); }, 2000);
    }

    // Resolves true when the text reached the clipboard.
    function copy() {
      var source = row.querySelector('.cmd-row__text');
      var text = source.textContent.trim();
      report(''); // a repeat of the same message is not announced otherwise
      return new Promise(function (resolve) {
        resolve(navigator.clipboard.writeText(text)); // throws here on plain http
      }).then(function () {
        report(copiedLabel(text));
        swapIcon();
        if (typeof opts.onCopy === 'function') opts.onCopy(text);
        return true;
      }, function (err) {
        selectText(source);
        report(FAILED);
        if (typeof opts.onError === 'function') opts.onError(err);
        return false;
      });
    }

    button.addEventListener('click', copy);

    var handle = {
      copy: copy,
      destroy: function () {
        button.removeEventListener('click', copy);
        clearTimeout(swapTimer);
        delete row.__artificerCopy;
      },
    };
    row.__artificerCopy = handle;
    return handle;
  }

  // Auto-enhance every [data-copy-row] now and on insert (SPA lifecycle,
  // matching ArtificerTree.observe). Returns a disconnect fn.
  function observe(root) {
    root = root || (typeof document !== 'undefined' ? document : null);
    if (!root) return function () {};
    function enhanceIn(scope) {
      if (scope.matches && scope.matches('[data-copy-row]')) enhance(scope);
      if (scope.querySelectorAll) {
        Array.prototype.forEach.call(scope.querySelectorAll('[data-copy-row]'), function (el) {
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

  var api = { enhance: enhance, observe: observe, copiedLabel: copiedLabel };
  if (typeof window !== 'undefined') window.ArtificerCopy = api;
  else if (typeof globalThis !== 'undefined') globalThis.ArtificerCopy = api;
})();
