/* Artificer · small interaction details.
   artificer.css ships the LOOK of each detail; this ships the parts CSS cannot
   do. Each one is shown live in live-spec/details.html.

   Wired by attribute:
     <button class="btn btn--destructive btn--hold" data-hold>Hold to delete</button>
         fires a bubbling "artificer:hold" event once held for 1 second
     <div class="menu-host" data-submenus>…</div>       submenus + safe triangle
     <button data-swipe-more>…</button>                 opens a .swipe-row's actions
     <button data-carousel-step="1" aria-controls="id">  moves a .carousel one card
     .has-tooltip                                       first waits, the next do not
     ArtificerMotion.observe(document);                 // wire all of them (SPA)

   Called by you:
     ArtificerMotion.roll(el, '1,204');                 // digits roll up or down
     ArtificerMotion.collapse(rowEl).then(…);           // fade, close the gap, remove
     ArtificerMotion.shake(inputEl);                    // after a refused submit
     ArtificerMotion.expand(cardEl, () => pageEl);      // the card grows into the page
     ArtificerMotion.optimistic({ show, save, onError }).set(true);

   Durations come from --dur-*, which are 0 under reduced motion. Zero means
   the change happens at once and its result is the same. */
(function () {
  'use strict';

  var HOLD_MS = 1000;
  var REARM_MS = 500;    // a double-click must not count as two presses
  var ARMED_MS = 5000;
  var TIP_WAIT_MS = 400;
  var TIP_COOL_MS = 300;
  var AIM_MS = 300;      // how long a resting pointer may still be "on its way"
  var FOCUSABLE = 'a[href],button:not([disabled]),input:not([disabled]),select:not([disabled]),textarea:not([disabled]),[tabindex]:not([tabindex="-1"])';

  function each(list, fn) { Array.prototype.forEach.call(list, fn); }

  // A --dur-* token in milliseconds. 0 when unset or under reduced motion.
  function ms(name) {
    var v = getComputedStyle(document.documentElement).getPropertyValue(name).trim();
    var n = parseFloat(v);
    if (!(n > 0)) return 0;
    return /[^m]s$/.test(v) ? n * 1000 : n;
  }
  function ease() {
    return getComputedStyle(document.documentElement).getPropertyValue('--ease').trim() || 'ease';
  }

  // --- pure: which digits changed, and which way (unit-tested, no DOM) ------
  // Characters pair from the right, so 99 → 100 rolls ones into ones.
  function rollPlan(from, to) {
    from = String(from);
    to = String(to);
    var a = parseFloat(from.replace(/[^\d.-]/g, ''));
    var b = parseFloat(to.replace(/[^\d.-]/g, ''));
    var shift = from.length - to.length;
    return {
      up: !(b < a),
      chars: to.split('').map(function (c, i) {
        var old = from.charAt(i + shift);
        return { char: c, from: old === c || !/\d/.test(c) ? null : old };
      }),
    };
  }

  // --- pure: is point p inside the triangle a, b, c? ------------------------
  function inTriangle(p, a, b, c) {
    function side(m, n) { return (p.x - n.x) * (m.y - n.y) - (m.x - n.x) * (p.y - n.y); }
    var d1 = side(a, b), d2 = side(b, c), d3 = side(c, a);
    return !((d1 < 0 || d2 < 0 || d3 < 0) && (d1 > 0 || d2 > 0 || d3 > 0));
  }

  // ── Rolling number ──────────────────────────────────────────────────────
  function roll(el, value) {
    if (!el) return;
    var to = String(value);
    var from = el.__artificerRoll ? el.__artificerRoll.to : el.textContent.trim();
    if (el.__artificerRoll) clearTimeout(el.__artificerRoll.timer);
    delete el.__artificerRoll;
    var time = ms('--dur-max');
    el.textContent = to;
    if (from === to || !time) return;

    var plan = rollPlan(from, to);
    el.textContent = '';
    plan.chars.forEach(function (c) {
      if (c.from === null) {
        el.appendChild(document.createTextNode(c.char));
        return;
      }
      // The real digit is the text; the old one is drawn by ::before.
      var slot = document.createElement('span');
      var digit = document.createElement('span');
      slot.className = 'roll__slot';
      digit.className = 'roll__digit' + (plan.up ? '' : ' roll__digit--down');
      digit.setAttribute('data-from', c.from);
      digit.textContent = c.char;
      slot.appendChild(digit);
      el.appendChild(slot);
    });
    el.__artificerRoll = {
      to: to,
      timer: setTimeout(function () {
        delete el.__artificerRoll;
        el.textContent = to;
      }, time),
    };
  }

  // ── Delete: fade the row, then close the gap ────────────────────────────
  // Resolves once the row is out of the page. Focus inside it moves to the
  // next row, else the previous one, else the list.
  function collapse(el) {
    if (!el || !el.parentNode) return Promise.resolve();
    if (el.__artificerCollapse) return el.__artificerCollapse;
    var parent = el.parentNode;

    function moveFocus() {
      if (!el.contains(document.activeElement)) return;
      var near = el.nextElementSibling || el.previousElementSibling;
      var target = near && (near.matches(FOCUSABLE) ? near : near.querySelector(FOCUSABLE));
      if (!target) {
        target = parent;
        if (!target.hasAttribute('tabindex')) target.setAttribute('tabindex', '-1');
      }
      target.focus({ preventScroll: true });
    }

    var fade = ms('--dur-instant');
    var close = ms('--dur-fast');
    moveFocus();
    if (!fade || !el.animate) {
      el.remove();
      return Promise.resolve();
    }

    el.style.pointerEvents = 'none';
    var done = el.animate({ opacity: [1, 0] }, { duration: fade, fill: 'forwards' }).finished
      .then(function () {
        var height = el.offsetHeight;
        var box = el;
        if (el.tagName === 'TR') {
          // A table row ignores height: 0, so a plain block stands in for it.
          var row = document.createElement('tr');
          var cell = document.createElement('td');
          box = document.createElement('div');
          row.setAttribute('aria-hidden', 'true');
          cell.colSpan = 1000;
          cell.style.cssText = 'padding:0;border:0';
          box.style.height = height + 'px';
          cell.appendChild(box);
          row.appendChild(cell);
          el.replaceWith(row);
          el = row;
        }
        var from = getComputedStyle(box);
        var gap = parseFloat(getComputedStyle(parent).rowGap) || 0;
        box.style.overflow = 'hidden';
        box.style.boxSizing = 'border-box';
        box.style.minHeight = '0';
        return box.animate([
          { height: height + 'px', paddingBlock: from.paddingBlock, marginBlock: from.marginBlock, borderBlockWidth: from.borderBlockWidth },
          { height: '0px', paddingBlock: '0px', marginBlock: '0px ' + -gap + 'px', borderBlockWidth: '0px' },
        ], { duration: close, easing: ease(), fill: 'forwards' }).finished;
      })
      .then(function () { el.remove(); });
    el.__artificerCollapse = done;
    return done;
  }

  // ── Shake: a submit was refused. The message still says why. ────────────
  function shake(el) {
    var time = ms('--dur-max');
    if (!el || !time || !el.animate) return;
    el.animate(
      { transform: ['none', 'translateX(-4px)', 'translateX(4px)', 'translateX(-2px)', 'none'] },
      { duration: time, easing: 'linear' }
    );
  }

  // ── Expand: a card grows into the view it opens ─────────────────────────
  // update() swaps the page and returns the element the card becomes.
  // Works in reverse too: pass the open view, and return the card.
  function expand(card, update) {
    var target;
    function swap() {
      if (card) card.style.viewTransitionName = '';
      target = update();
      if (!target) return;
      if (!target.contains(document.activeElement)) {
        if (!target.matches(FOCUSABLE) && !target.hasAttribute('tabindex')) target.setAttribute('tabindex', '-1');
        target.focus({ preventScroll: true });
      }
    }
    if (!card || !document.startViewTransition || !ms('--dur-max')) {
      swap();
      return Promise.resolve();
    }
    card.style.viewTransitionName = 'artificer-expand';
    return document.startViewTransition(function () {
      swap();
      if (target) target.style.viewTransitionName = 'artificer-expand';
    }).finished.then(function () {
      if (target) target.style.viewTransitionName = '';
    });
  }

  // ── Optimistic change: show it now, save it after ───────────────────────
  // show(value) paints; save(value) returns a promise. When the newest save
  // fails, the last saved value comes back and onError(err) explains.
  function optimistic(opts) {
    var saved = opts.value;
    var savedAt = 0;
    var turn = 0;
    return {
      set: function (value) {
        var mine = ++turn;
        opts.show(value);
        return new Promise(function (resolve) { resolve(opts.save(value)); }).then(function () {
          if (mine > savedAt) { saved = value; savedAt = mine; }
          return true;
        }, function (err) {
          if (mine === turn) {
            opts.show(saved);
            if (typeof opts.onError === 'function') opts.onError(err);
          }
          return false;
        });
      },
    };
  }

  var noop = { destroy: function () {} };

  // ── Hold to confirm ─────────────────────────────────────────────────────
  // Hold 1 second, by pointer, Space or Enter. For anyone who cannot hold,
  // and for assistive tech that only clicks: a short press changes the label
  // to "Press again", and a second press within 5 seconds confirms.
  function hold(button, opts) {
    opts = opts || {};
    if (!button) return noop;
    if (button.__artificerHold) return button.__artificerHold;

    var label = button.querySelector('[data-hold-label]') || button;
    var text = label.textContent;
    var again = button.getAttribute('data-hold-again') || 'Press again';
    var status = document.createElement('span');
    status.className = 'sr-only';
    status.setAttribute('role', 'status');
    button.insertAdjacentElement('afterend', status);

    var timer = 0, armedTimer = 0, armedAt = 0, fired = false;

    function disarm() {
      clearTimeout(armedTimer);
      if (!armedAt) return;
      armedAt = 0;
      label.textContent = text;
      button.style.minWidth = '';
      status.textContent = '';
    }
    function arm() {
      button.style.minWidth = button.offsetWidth + 'px'; // the shorter label must not move the page
      armedAt = Date.now();
      label.textContent = again;
      status.textContent = again;
      armedTimer = setTimeout(disarm, ARMED_MS);
    }
    function confirm() {
      disarm();
      stop();
      button.dispatchEvent(new CustomEvent('artificer:hold', { bubbles: true }));
      if (typeof opts.onConfirm === 'function') opts.onConfirm();
    }
    function start() {
      if (timer || button.disabled) return;
      fired = false;
      button.classList.add('is-holding');
      timer = setTimeout(function () { fired = true; confirm(); }, HOLD_MS);
    }
    function stop() {
      clearTimeout(timer);
      timer = 0;
      button.classList.remove('is-holding');
    }

    function onDown(e) { if (e.button === 0) start(); }
    function onKeydown(e) {
      if (e.key !== ' ' && e.key !== 'Enter') return;
      e.preventDefault(); // Enter would click at once, and again on every repeat
      if (!e.repeat) start();
    }
    function onKeyup(e) {
      if (e.key !== ' ' && e.key !== 'Enter') return;
      e.preventDefault();
      if (!timer) { fired = false; return; } // it already confirmed, or never started
      stop();
      press();
    }
    // Every short press ends here: a mouse or finger click, a released key,
    // and the bare click a screen reader or voice control sends.
    function press() {
      if (!armedAt) arm();
      else if (Date.now() - armedAt >= REARM_MS) confirm();
    }
    function onClick(e) {
      e.preventDefault(); // never submit a form from a short press
      stop();
      if (fired) { fired = false; return; }
      press();
    }
    function onMenu(e) { if (timer) e.preventDefault(); } // a long touch opens one

    function onLeave() { stop(); fired = false; } // no click follows a release outside

    var wired = {
      pointerdown: onDown, pointerup: stop, pointerleave: onLeave, pointercancel: onLeave,
      keydown: onKeydown, keyup: onKeyup, blur: stop, click: onClick, contextmenu: onMenu,
    };
    Object.keys(wired).forEach(function (type) { button.addEventListener(type, wired[type]); });

    var handle = {
      destroy: function () {
        stop();
        disarm();
        Object.keys(wired).forEach(function (type) { button.removeEventListener(type, wired[type]); });
        status.remove();
        delete button.__artificerHold;
      },
    };
    button.__artificerHold = handle;
    return handle;
  }

  // ── Submenus with a safe triangle ───────────────────────────────────────
  // The host holds the parent .menu and, beside it, one [role="menu"] panel
  // per submenu. A parent item names its panel with aria-controls.
  function submenus(host) {
    if (!host) return noop;
    if (host.__artificerSubmenus) return host.__artificerSubmenus;
    var root = host.querySelector('[role="menu"]');
    if (!root) return noop;

    var item = null, panel = null, last = null, here = null, timer = 0;

    function panelOf(el) {
      var id = el && el.getAttribute('aria-haspopup') === 'menu' && el.getAttribute('aria-controls');
      return id ? document.getElementById(id) : null;
    }
    function close(refocus) {
      clearTimeout(timer);
      if (!panel) return;
      panel.hidden = true;
      item.setAttribute('aria-expanded', 'false');
      if (refocus) item.focus();
      item = panel = null;
    }
    function open(el, focus) {
      var next = panelOf(el);
      if (panel !== next) {
        close(false);
        item = el;
        panel = next;
        panel.hidden = false;
        item.setAttribute('aria-expanded', 'true');
        place();
      }
      if (focus) {
        var first = panel.querySelector('[role="menuitem"]');
        if (first) first.focus();
      }
    }
    // Beside its item: right, else left, else kept inside the window.
    function place() {
      var box = host.getBoundingClientRect();
      var menu = root.getBoundingClientRect();
      var width = panel.offsetWidth;
      var view = document.documentElement.clientWidth;
      var left = menu.right;
      if (left + width > view) left = menu.left - width;
      if (left < 0) left = Math.max(0, view - width);
      panel.style.left = left - box.left + 'px';
      panel.style.top = item.getBoundingClientRect().top - box.top + 'px';
    }
    // Is the pointer still heading for the open panel?
    function aiming() {
      if (!panel || !last || !here) return false;
      var r = panel.getBoundingClientRect();
      var x = here.x < r.left ? r.left : r.right;
      return inTriangle(here, last, { x: x, y: r.top - 8 }, { x: x, y: r.bottom + 8 });
    }
    function settle(el) {
      if (panelOf(el)) open(el, false);
      else close(false);
    }

    function onMove(e) {
      if (e.pointerType === 'touch') return;
      last = here;
      here = { x: e.clientX, y: e.clientY };
      if (panel && panel.contains(e.target)) { clearTimeout(timer); return; }
      var el = e.target.closest('[role="menuitem"]');
      if (!el || !root.contains(el) || el === item) { clearTimeout(timer); return; }
      clearTimeout(timer);
      if (aiming()) timer = setTimeout(function () { settle(el); }, AIM_MS);
      else settle(el);
    }
    function onLeave(e) {
      if (e.pointerType === 'touch') return;
      clearTimeout(timer);
      if (!host.contains(document.activeElement)) timer = setTimeout(function () { close(false); }, AIM_MS);
    }
    function onClick(e) {
      var el = e.target.closest('[role="menuitem"]');
      if (el && root.contains(el) && panelOf(el)) open(el, e.detail === 0);
    }
    function onKeydown(e) {
      var el = e.target.closest('[role="menuitem"]');
      if (!el) return;
      if (root.contains(el)) {
        if (panelOf(el) && (e.key === 'ArrowRight' || e.key === 'Enter' || e.key === ' ')) {
          e.preventDefault();
          open(el, true);
        } else if (panel && e.key === 'Escape') {
          e.stopPropagation();
          close(false);
        }
      } else if (panel && panel.contains(el) && (e.key === 'ArrowLeft' || e.key === 'Escape')) {
        e.preventDefault();
        e.stopPropagation(); // one Escape closes one level
        close(true);
      }
    }
    function onFocusout(e) {
      if (!host.contains(e.relatedTarget)) close(false);
    }

    each(root.querySelectorAll('[aria-haspopup="menu"]'), function (el) { el.setAttribute('aria-expanded', 'false'); });
    host.addEventListener('pointermove', onMove);
    host.addEventListener('pointerleave', onLeave);
    host.addEventListener('click', onClick);
    host.addEventListener('keydown', onKeydown);
    host.addEventListener('focusout', onFocusout);

    var handle = {
      close: function () { close(false); },
      destroy: function () {
        close(false);
        host.removeEventListener('pointermove', onMove);
        host.removeEventListener('pointerleave', onLeave);
        host.removeEventListener('click', onClick);
        host.removeEventListener('keydown', onKeydown);
        host.removeEventListener('focusout', onFocusout);
        delete host.__artificerSubmenus;
      },
    };
    host.__artificerSubmenus = handle;
    return handle;
  }

  // ── Swipe row: a visible button that does what the swipe does ───────────
  function swipeMore(button) {
    if (!button) return noop;
    if (button.__artificerSwipe) return button.__artificerSwipe;
    var row = button.closest('.swipe-row');
    var actions = row && row.querySelector('.swipe-row__actions');
    if (!actions) return noop;

    function slide(left) {
      row.scrollTo({ left: left, behavior: ms('--dur-fast') ? 'smooth' : 'auto' });
    }
    function onClick() {
      var first = actions.querySelector(FOCUSABLE);
      if (first) first.focus({ preventScroll: true });
      slide(row.scrollWidth);
    }
    function onFocusout(e) {
      if (!actions.contains(e.relatedTarget)) slide(0);
    }
    function onKeydown(e) {
      if (e.key !== 'Escape') return;
      e.stopPropagation();
      button.focus({ preventScroll: true });
    }
    button.addEventListener('click', onClick);
    actions.addEventListener('focusout', onFocusout);
    actions.addEventListener('keydown', onKeydown);
    var handle = {
      destroy: function () {
        button.removeEventListener('click', onClick);
        actions.removeEventListener('focusout', onFocusout);
        actions.removeEventListener('keydown', onKeydown);
        delete button.__artificerSwipe;
      },
    };
    button.__artificerSwipe = handle;
    return handle;
  }

  // ── Carousel buttons: one card back or on. They go quiet at the ends but
  // keep focus, so aria-disabled rather than disabled.
  function carouselStep(button) {
    if (!button) return noop;
    if (button.__artificerStep) return button.__artificerStep;
    var strip = document.getElementById(button.getAttribute('aria-controls'));
    var by = parseInt(button.getAttribute('data-carousel-step'), 10);
    if (!strip || !by) return noop;

    function atEnd() {
      var left = Math.abs(strip.scrollLeft);
      return by < 0 ? left < 2 : left > strip.scrollWidth - strip.clientWidth - 2;
    }
    function mark() { button.setAttribute('aria-disabled', atEnd() ? 'true' : 'false'); }
    function onClick() {
      var card = strip.firstElementChild;
      if (!card || atEnd()) return;
      var gap = parseFloat(getComputedStyle(strip).columnGap) || 0;
      strip.scrollBy({ left: by * (card.offsetWidth + gap), behavior: ms('--dur-fast') ? 'smooth' : 'auto' });
    }
    button.addEventListener('click', onClick);
    strip.addEventListener('scroll', mark, { passive: true });
    mark();
    var handle = {
      destroy: function () {
        button.removeEventListener('click', onClick);
        strip.removeEventListener('scroll', mark);
        delete button.__artificerStep;
      },
    };
    button.__artificerStep = handle;
    return handle;
  }

  // ── Tooltips: the first one waits, its neighbors do not ─────────────────
  // Only sets data-tips on <html>; artificer.css does the rest. Keyboard focus
  // never waits. Without this module every tooltip shows at once, as before.
  function tooltips() {
    var html = document.documentElement;
    if (html.__artificerTips) return html.__artificerTips;
    var timer = 0;
    function set(state, wait) {
      clearTimeout(timer);
      timer = setTimeout(function () { html.setAttribute('data-tips', state); }, wait);
    }
    function tip(node) { return node && node.closest ? node.closest('.has-tooltip') : null; }
    function onOver(e) {
      if (tip(e.target) && tip(e.target) !== tip(e.relatedTarget)) set('warm', TIP_WAIT_MS);
    }
    function onOut(e) {
      if (tip(e.target) && tip(e.target) !== tip(e.relatedTarget)) set('cold', TIP_COOL_MS);
    }
    html.setAttribute('data-tips', 'cold');
    document.addEventListener('pointerover', onOver);
    document.addEventListener('pointerout', onOut);
    var handle = {
      destroy: function () {
        clearTimeout(timer);
        document.removeEventListener('pointerover', onOver);
        document.removeEventListener('pointerout', onOut);
        html.removeAttribute('data-tips');
        delete html.__artificerTips;
      },
    };
    html.__artificerTips = handle;
    return handle;
  }

  var HOOKS = [
    ['[data-hold]', hold],
    ['[data-submenus]', submenus],
    ['[data-swipe-more]', swipeMore],
    ['[data-carousel-step]', carouselStep],
  ];

  // Wire every hook now and on insert (SPA lifecycle, matching
  // ArtificerTabs.observe). Returns a disconnect fn.
  function observe(root) {
    root = root || (typeof document !== 'undefined' ? document : null);
    if (!root) return function () {};
    function enhanceIn(scope) {
      HOOKS.forEach(function (h) {
        if (scope.matches && scope.matches(h[0])) h[1](scope);
        if (scope.querySelectorAll) each(scope.querySelectorAll(h[0]), function (el) { h[1](el); });
      });
    }
    tooltips();
    enhanceIn(root);
    if (typeof MutationObserver === 'undefined') return function () {};
    var mo = new MutationObserver(function (muts) {
      muts.forEach(function (m) {
        each(m.addedNodes || [], function (n) {
          if (n.nodeType === 1) enhanceIn(n);
        });
      });
    });
    mo.observe(root === document ? document.body : root, { childList: true, subtree: true });
    return function () {
      mo.disconnect();
    };
  }

  var api = {
    observe: observe,
    hold: hold,
    submenus: submenus,
    swipeMore: swipeMore,
    carouselStep: carouselStep,
    tooltips: tooltips,
    roll: roll,
    collapse: collapse,
    shake: shake,
    expand: expand,
    optimistic: optimistic,
    rollPlan: rollPlan,
    inTriangle: inTriangle,
  };
  if (typeof window !== 'undefined') window.ArtificerMotion = api;
  else if (typeof globalThis !== 'undefined') globalThis.ArtificerMotion = api;
})();
