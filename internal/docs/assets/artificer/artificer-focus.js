/* Artificer · focus-trap helper for modals & popovers.
   Usage:
     const trap = ArtificerFocus.trap(modalEl);
     // ... when closing:
     trap.release();
   Behavior: tab/shift-tab cycles within element; Esc fires onEscape if provided;
   focus is restored to the previously-focused element on release.
   A click on plain text focuses the element itself (it gets tabindex="-1" while
   trapped), so Esc and Tab keep working.
   SPA note: focusables are recomputed on EVERY Tab, so controls added while
   open are reachable automatically — no re-trap needed. Only INITIAL focus is
   set at trap() time; if you swap content and want focus reset, release() then
   trap() again. */
(function () {
  'use strict';
  const FOCUSABLE = 'a[href],button:not([disabled]),input:not([disabled]),select:not([disabled]),textarea:not([disabled]),[tabindex]:not([tabindex="-1"])';

  function trap(el, opts) {
    opts = opts || {};
    const previouslyFocused = document.activeElement;
    const focusables = () => Array.from(el.querySelectorAll(FOCUSABLE)).filter(n => !n.hasAttribute('inert') &&
      // focus() does nothing on a hidden node, e.g. a theme toggle not bound yet
      getComputedStyle(n).visibility !== 'hidden' &&
      // nor on one in a display:none subtree; as the last item it let Tab escape
      (!n.checkVisibility || n.checkVisibility()));

    // Without this, a click on the panel's text sends focus to <body>, where
    // onKey hears nothing and Escape stops working
    const madeFocusable = !el.hasAttribute('tabindex');
    if (madeFocusable) el.tabIndex = -1;

    // Move focus to first focusable, or the container itself
    (focusables()[0] || el).focus();

    function onKey(e) {
      if (e.key === 'Escape' && opts.onEscape) { opts.onEscape(e); return; }
      if (e.key !== 'Tab') return;
      const items = focusables();
      if (items.length === 0) { e.preventDefault(); return; }
      const firstEl = items[0];
      const lastEl  = items[items.length - 1];
      const active = document.activeElement;
      if (e.shiftKey && (active === firstEl || active === el)) { e.preventDefault(); lastEl.focus(); }
      else if (!e.shiftKey && (active === lastEl || active === el)) { e.preventDefault(); firstEl.focus(); }
    }
    el.addEventListener('keydown', onKey);

    return {
      release() {
        el.removeEventListener('keydown', onKey);
        if (previouslyFocused && previouslyFocused.focus) previouslyFocused.focus();
        if (madeFocusable) el.removeAttribute('tabindex');
      }
    };
  }

  window.ArtificerFocus = { trap };
})();
