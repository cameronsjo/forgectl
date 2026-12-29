// Artificer · theme handling (persisted in localStorage, shared across pages)
//
// Three modes, one key: 'dark' | 'light' | 'auto'. Explicit modes pin the
// theme; 'auto' (or nothing stored) follows prefers-color-scheme live. The
// canonical control is an EMPTY
// <div class="theme-switch" data-theme-switch></div>
// — bind() fills it with three buttons, Dark / Light / Auto, and marks the
// one in use with aria-pressed. It goes last: the foot of the side menu, or
// the foot of the page.
//
// The older one-button control, <button data-theme-toggle>, still works. It
// cycles dark → light → auto. An empty one gets a [data-theme-label] span
// that names the current mode; markup that ships its own children is kept.
//
// artificer.css hides [data-theme-toggle] until reflect() sets
// data-theme-mode, so a page without JavaScript shows no dead button (#531).
(function () {
  var KEY = 'artificer.theme';
  var MODES = ['dark', 'light', 'auto'];
  var LABELS = { dark: 'Dark', light: 'Light', auto: 'Auto' };

  function systemTheme() {
    return window.matchMedia &&
      window.matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark';
  }

  function storedMode() {
    var s = null;
    try { s = localStorage.getItem(KEY); } catch (e) {}
    return MODES.indexOf(s) > -1 ? s : 'auto';
  }

  function resolvedTheme(mode) {
    return mode === 'auto' ? systemTheme() : mode;
  }

  function syncColorSchemeMeta(mode, theme) {
    var meta = document.querySelector && document.querySelector('meta[name="color-scheme"]');
    if (meta) meta.setAttribute('content', mode === 'auto' ? 'light dark' : theme);
  }

  // Paint the mode everywhere: the html attribute, <meta name="color-scheme">,
  // plus state narration on every toggle (data-theme-mode for styling hooks,
  // aria-label/title for people, the legacy label span if present).
  function reflect(mode) {
    var theme = resolvedTheme(mode);
    document.documentElement.setAttribute('data-theme', theme);
    syncColorSchemeMeta(mode, theme);
    var next = MODES[(MODES.indexOf(mode) + 1) % MODES.length];
    var state = mode === 'auto' ? 'auto (' + theme + ')' : mode;
    document.querySelectorAll('[data-theme-toggle]').forEach(function (b) {
      b.setAttribute('data-theme-mode', mode);
      b.setAttribute('aria-label', 'Theme: ' + state + '. Switch to ' + next + '.');
      b.setAttribute('title', 'Theme: ' + state);
      var label = b.querySelector('[data-theme-label]');
      if (label) label.textContent = LABELS[mode];
    });
    document.querySelectorAll('[data-theme-switch] [data-theme-set]').forEach(function (b) {
      b.setAttribute('aria-pressed', String(b.getAttribute('data-theme-set') === mode));
    });
  }

  function apply(next) {
    if (MODES.indexOf(next) === -1) {
      console.warn('[artificer/theme] Unknown mode: ' + next);
      return;
    }
    try { localStorage.setItem(KEY, next); } catch (e) {}
    reflect(next);
  }

  // --dur-max in ms: 0 under reduced motion, or without artificer.css.
  function wipeMs() {
    var v = getComputedStyle(document.documentElement).getPropertyValue('--dur-max').trim();
    var n = parseFloat(v);
    if (!(n > 0)) return 0;
    return /[^m]s$/.test(v) ? n * 1000 : n;
  }

  // A press on a theme control: the new theme spreads out from that control.
  // Only a press does this. apply() and an OS change switch at once.
  var wiping = null;
  function press(control, next) {
    var html = document.documentElement;
    var time = document.startViewTransition ? wipeMs() : 0;
    if (!time || resolvedTheme(next) === html.getAttribute('data-theme')) {
      apply(next);
      return;
    }
    var r = control.getBoundingClientRect();
    var x = r.left + r.width / 2;
    var y = r.top + r.height / 2;
    var far = Math.hypot(Math.max(x, innerWidth - x), Math.max(y, innerHeight - y));
    var at = 'px at ' + x + 'px ' + y + 'px)';
    html.setAttribute('data-theme-wipe', '');
    var vt = document.startViewTransition(function () { apply(next); });
    vt.ready.then(function () {
      html.animate(
        { clipPath: ['circle(0' + at, 'circle(' + far + at] },
        {
          duration: time,
          easing: getComputedStyle(html).getPropertyValue('--ease').trim() || 'ease',
          pseudoElement: '::view-transition-new(root)',
        }
      );
    }, function () {}); // skipped (hidden tab, or a second press): the theme still changed
    wiping = vt;
    vt.finished.then(function () {
      if (wiping === vt) html.removeAttribute('data-theme-wipe'); // not a newer press's
    });
  }

  function nextMode() {
    return MODES[(MODES.indexOf(storedMode()) + 1) % MODES.length];
  }

  function toggle() {
    apply(nextMode());
  }

  // An empty button gets the mode's name; buttons that ship their own children
  // (dot + label, or a consumer's custom icon) are left untouched.
  function ensureLabel(b) {
    if (b.firstElementChild) return;
    var label = document.createElement('span');
    label.setAttribute('data-theme-label', '');
    b.appendChild(label);
  }

  // Fill an empty switch host with one button per mode.
  function fillSwitch(host) {
    host.setAttribute('role', 'group');
    if (!host.getAttribute('aria-label')) host.setAttribute('aria-label', 'Theme');
    MODES.forEach(function (mode) {
      var b = document.createElement('button');
      b.setAttribute('type', 'button');
      b.setAttribute('class', 'theme-switch__mode');
      b.setAttribute('data-theme-set', mode);
      b.textContent = LABELS[mode];
      b.addEventListener('click', function () { press(b, mode); });
      host.appendChild(b);
    });
  }

  function bind() {
    var fresh = false;
    document.querySelectorAll('[data-theme-toggle]').forEach(function (b) {
      if (b.dataset.themeBound === '1') return;
      b.dataset.themeBound = '1';
      fresh = true;
      ensureLabel(b);
      b.addEventListener('click', function () { press(b, nextMode()); });
    });
    document.querySelectorAll('[data-theme-switch]').forEach(function (host) {
      if (host.firstElementChild) return;
      fresh = true;
      fillSwitch(host);
    });
    if (fresh) reflect(storedMode());
  }

  // In auto, track the OS preference live. Pinned modes ignore the event.
  if (window.matchMedia) {
    var mq = window.matchMedia('(prefers-color-scheme: light)');
    var onChange = function () { if (storedMode() === 'auto') reflect('auto'); };
    if (mq.addEventListener) mq.addEventListener('change', onChange);
    else if (mq.addListener) mq.addListener(onChange);
  }

  // Early paint: an explicit stored mode applies before bind so pages
  // without the pre-paint bootstrap still land on the pinned theme fast.
  if (storedMode() !== 'auto') {
    document.documentElement.setAttribute('data-theme', storedMode());
  }

  // SPA lifecycle — auto-hydrate nodes inserted after first paint. Returns a
  // disconnect fn. Idempotent guards make the re-scan cheap (done nodes skip).
  function observe(root) {
    root = root || document.body;
    bind();
    if (typeof MutationObserver === 'undefined') return function () {};
    var schedule = window.requestAnimationFrame
      ? function (cb) { window.requestAnimationFrame(cb); }
      : function (cb) { window.setTimeout(cb, 0); };
    var scheduled = false;
    var mo = new MutationObserver(function () {
      if (scheduled) return;
      scheduled = true;
      schedule(function () { scheduled = false; bind(); });
    });
    mo.observe(root, { childList: true, subtree: true });
    return function () { mo.disconnect(); };
  }
  // KEY is exposed as the ONE canonical definition of the persistence key
  // (#36 item 1): framework adapters read window.ArtificerTheme.KEY instead of
  // re-hardcoding the 'artificer.theme' literal, so the dot/hyphen split can't
  // reopen. This is a classic <script> (not an ESM), so the key ships on the
  // runtime object rather than as an `export`.
  window.ArtificerTheme = { apply: apply, toggle: toggle, bind: bind, observe: observe, KEY: KEY };

  // Auto-bind on DOM ready, then arm the MutationObserver for SPA use —
  // the same autoInit shape as artificer-icons.js. observe() calls bind()
  // internally, so static pages see no double-scan; SPA-mounted
  // [data-theme-toggle] and [data-theme-switch] nodes now bind without manual observe() arming.
  var disconnectBodyObserver = null;
  function autoInit() {
    if (disconnectBodyObserver) {
      disconnectBodyObserver();
      disconnectBodyObserver = null;
    }
    if (typeof MutationObserver !== 'undefined') {
      disconnectBodyObserver = observe(document.body);
    } else {
      bind();
    }
  }
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', autoInit);
  } else {
    autoInit();
  }

  // Astro View Transitions (#530): swaps replace <html> attributes and <body>.
  // Carry data-theme + <meta name="color-scheme"> onto the incoming document
  // before swap so there is no flash, then re-bind/re-observe after swap.
  if (document.addEventListener) {
    document.addEventListener('astro:before-swap', function (ev) {
      var doc = ev && ev.newDocument;
      if (!doc || !doc.documentElement) return;
      var mode = storedMode();
      var theme = resolvedTheme(mode);
      doc.documentElement.setAttribute('data-theme', theme);
      var meta = doc.querySelector && doc.querySelector('meta[name="color-scheme"]');
      if (meta) meta.setAttribute('content', mode === 'auto' ? 'light dark' : theme);
    });
    document.addEventListener('astro:page-load', autoInit);
  }
})();
