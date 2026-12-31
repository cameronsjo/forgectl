/* ═══════════════════════════════════════════════════════════════════════════
   ARTIFICER · Whimsy helper · v2.0.0
   ─────────────────────────────────────────────────────────────────────────
   Tiny, dependency-free. Pairs with artificer-whimsy.css. Exposes window.Whimsy.

     Whimsy.hydrate(root?)          split [data-whimsy~="wave"] into bobbing
                                    .whimsy-char spans (staggered sine wave).
     Whimsy.watch(input, opts)      ignite a target when a trigger word is
                                    typed — the "ultrathink" gesture.
                                    opts = { triggers:[…], target?, onIgnite?,
                                             onClear?, loops?, settle? }
     Whimsy.celebrate(el, ms?)      one-shot: light el up, hold for ms (default
                                    2600), then dissolve out with a graceful
                                    opacity fade (celebrate(el, {dissolve:false})
                                    for the old hard clear). For whimsical
                                    operations (deploy succeeded, streak hit).
     Whimsy.dissolve(el, opts?)     graceful exit: hold (flowing) → opacity
                                    fade-out → clear. Reduced-motion collapses
                                    to an instant clear. opts = { hold?, fade? }
                                    — omitted values read the element's live
                                    --whimsy-dissolve-hold/-fade. Returns
                                    cancel() — aborts the exit, leaving the
                                    element lit (does not remove "whimsy").
     Whimsy.parseMs(v)              PURE — parse a CSS <time> ("800ms" |
                                    "1.5s") into ms; NaN if unparseable.
                                    Internal utility, exposed for testing.
     Whimsy.greeting(root?)         swap [data-whimsy-greeting] elements to the
                                    seasonal footer line — June → "happy pride"
                                    + vivid flow; off-season → the inline text
                                    + glacial flow. Graceful without JS.
                                    data-whimsy-greeting-counter="…" adds a
                                    second line, off-season only: the greeting
                                    becomes a button, and a press or a mouse
                                    over it reveals the line for good.
     Whimsy.greetingFor(date?, opts) PURE — the greeting spec for a date
                                    (date defaults to today when omitted):
                                    { season, text, classes, counter? }. opts =
                                    { default?, defaultClass?, counter? }.
                                    Unit-tested.
     Whimsy.run(el, opts)           ignite el, then settle after opts.loops
                                    hue-cycles. For long "thinking" states.
                                    opts = { loops?, settle? }
     Whimsy.scheduleSettle(el, n, mode, opts?)  rest el after n loops; returns
                                    cancel(). opts = { seconds?, group? }.
     Whimsy.starfield(el, opts?)    render a seeded starfield into a night sky
                                    ([data-whimsy~="sky"] hydrates on its own)
                                    and rest it with its wordmark on one timer.
                                    opts = { seed?, count?, sparkles?, clear?,
                                             loops?, settle? }
     Whimsy.starPositions(seed, opts?)  PURE — the star placement behind
                                    starfield(). Deterministic per seed.
     Whimsy.SKY_SEED                the fleet seed: the sky a site gets when it
                                    names no seed of its own.
     Whimsy.mulberry32(seed)        PURE — the seeded PRNG starPositions draws.
     Whimsy.settle(el, mode) / .unsettle(el)   manual rest / wake.
                                    mode: "static" (default) | "glacial".
     Whimsy.ignite(el) / .clear(el) manual toggle.

   Doctrine (see CLAUDE.md § Whimsy): opt-in, one whimsy moment per view,
   never on errors / destructive actions / data. Reduced-motion is handled in
   CSS — this file adds no motion the stylesheet can't switch off.
   ═══════════════════════════════════════════════════════════════════════════ */
(function () {
  "use strict";

  // igniteEl is the opposite of clearEl (below) — un-clearing lets a fresh
  // celebrate()/run()/ignite() re-light an element the caller previously
  // turned off on purpose.
  function igniteEl(el) {
    if (!el) return;
    delete el.dataset.whimsyCleared;
    el.classList.add("whimsy");
  }

  /* ── Dissolve bookkeeping ── el → in-flight { t1, t2 } timers ──────────────
     One entry per element currently mid-exit. cancelDissolve() is the single
     full-cleanup path: cancels both timers, drops the dissolving class and
     any inline fade override, forgets the entry. Called by clearEl() (so an
     external hard clear can never orphan a dissolve chain mid-fade) and by
     dissolve()/celebrate() (both to implement the returned cancel(), and to
     cancel any PRIOR chain before arming a new one — element reuse, e.g. a
     double-celebrate, must not let an old timer clear the new run out from
     under it). */
  var dissolveTimers = new WeakMap();
  function cancelDissolve(el) {
    if (!el) return;
    var timers = dissolveTimers.get(el);
    if (timers) {
      window.clearTimeout(timers.t1);
      window.clearTimeout(timers.t2);
      dissolveTimers.delete(el);
    }
    el.classList.remove("whimsy--dissolving");
    el.style.removeProperty("--whimsy-dissolve-fade");
  }

  // Marks the element so the now-permanent observe() (autoInit, #325) can't
  // re-light it: hydrate() skips a data-whimsy node flagged whimsyCleared,
  // making a manual clear/dissolve durable across later DOM mutations
  // instead of just the one hydrate pass a one-shot DOMContentLoaded used to
  // guarantee. igniteEl() clears the flag so a fresh celebrate/run/ignite
  // can still re-light it on purpose.
  function clearEl(el) {
    if (!el) return;
    cancelDissolve(el);
    el.classList.remove("whimsy");
    el.dataset.whimsyCleared = "1";
  }

  /* ── Settle ── flow for N hue-cycles, then come to rest ────────────────── */

  /* One flow cycle, in seconds, read from the element's live --whimsy-speed. */
  function flowSeconds(el) {
    var s = (getComputedStyle(el).getPropertyValue("--whimsy-speed") || "7s").trim();
    var n = parseFloat(s) || 7;
    return /ms\s*$/.test(s) ? n / 1000 : n;
  }

  function unsettle(el) {
    if (el) el.classList.remove("whimsy--settled", "whimsy--glacial");
  }
  function settle(el, mode) {
    if (!el) return;
    unsettle(el);
    el.classList.add(mode === "glacial" ? "whimsy--glacial" : "whimsy--settled");
  }

  /* Rest `el` after `loops` hue-cycles. loops <= 0 / Infinity = never settle.
     mode: "static" (default) | "glacial". Returns a cancel() fn.
     opts = { seconds?, group? } — seconds overrides the cycle length (default:
     the element's live --whimsy-speed); group also settles every .whimsy-star
     and .whimsy inside el on the same tick, so a sky and the wordmark it
     frames rest together as one whimsy moment (#501). */
  function scheduleSettle(el, loops, mode, opts) {
    if (!el || !loops || loops === Infinity || loops <= 0) return function () {};
    opts = opts || {};
    var seconds = opts.seconds > 0 ? opts.seconds : flowSeconds(el);
    var id = window.setTimeout(function () {
      settle(el, mode);
      if (!opts.group) return;
      var inner = el.querySelectorAll(".whimsy-star, .whimsy");
      for (var i = 0; i < inner.length; i++) settle(inner[i], mode);
    }, seconds * loops * 1000);
    return function cancel() { window.clearTimeout(id); };
  }

  /* Ignite `el` and (optionally) settle it after a finite run. For whimsical
     operations and long "thinking" states without an input to watch.
     opts = { loops?, settle? }. Returns a cancel() fn for the settle timer. */
  function run(el, opts) {
    opts = opts || {};
    unsettle(el);
    igniteEl(el);
    return scheduleSettle(el, opts.loops, opts.settle);
  }

  /* Split an element's text into staggered .whimsy-char spans so the sine
     bob travels across the word. Idempotent — re-running skips done nodes. */
  function splitWave(el) {
    if (!el || el.dataset.whimsyHydrated === "1") return;
    var text = el.textContent;
    el.textContent = "";
    var n = 0;
    for (var i = 0; i < text.length; i++) {
      var ch = text[i];
      var span = document.createElement("span");
      span.className = "whimsy-char";
      span.textContent = ch;
      // stagger the bob + hue so the wave reads as travelling, not pulsing
      span.style.setProperty("--d", (n * -0.09).toFixed(2) + "s");
      el.appendChild(span);
      if (ch !== " ") n++;
    }
    el.dataset.whimsyHydrated = "1";
  }

  /* ── Night sky ── seeded starfield (#501) ──────────────────────────────────
     The algorithm is a contract: a starfield spec describes it draw by draw
     so native ports reproduce the same sky from the same seed, and a
     conformance table pins it. Change the draw order here and both must move
     with it. */

  // Tints are token ROLE names; CSS resolves each through
  // color-mix(in oklab, var(--<role>) 70%, var(--fg)). Index order is part of
  // the contract — a draw picks by index.
  var STAR_TINTS = ["accent", "attention", "brand-purple-bright", "steel", "success"];
  // Star radii in px at 1×, the stars2.py set (duplicates weight the draw).
  var STAR_SIZES = [1.3, 1.4, 1.7, 1.7, 2.0, 2.3, 2.6];
  var SPARKLE_RADIUS = 11;
  var MAX_ATTEMPTS = 5000;
  var MAX_SPARKLE_PICKS = 100;
  // The fleet seed: every Artificer sky draws from it unless it passes its
  // own seed, and so does the app-icon recipe. Changing it changes the sky on every site (#539).
  var SKY_SEED = 20260925;
  var SKY_DEFAULTS = {
    count: 48,
    sparkles: 4,
    spacing: 0.034,            // min distance between star centers, 0–1 units
    topBias: 0.15,             // density falloff: accept if draw <= 1 + topBias - t
    bounds: [0.04, 0.03, 0.96, 0.97],  // x0, y0, x1, y1 — where stars may land
    clear: null                // { cx, cy, rx, ry } ellipse kept empty, or null
  };

  /* PURE — mulberry32, integer-only (Math.imul + >>>) so every language with
     wrapping 32-bit multiply reproduces it exactly. Returns a draw fn → [0, 1). */
  function mulberry32(seed) {
    var a = seed >>> 0;
    return function () {
      a = (a + 0x6d2b79f5) >>> 0;
      var t = Math.imul(a ^ (a >>> 15), a | 1);
      t = (t + Math.imul(t ^ (t >>> 7), t | 61)) ^ t;
      return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
    };
  }

  function quantize(v) { return Math.round(v * 1e6) / 1e6; }

  function toSeed(seed) {
    var n = typeof seed === "string" && seed.trim() !== "" ? Number(seed) : seed;
    if (typeof n !== "number" || !isFinite(n) || Math.floor(n) !== n) {
      throw new TypeError("Whimsy.starPositions: seed must be an integer, got " + JSON.stringify(seed));
    }
    return n >>> 0;
  }

  /* PURE — place a seeded starfield. Returns
     [{ x, y, r, o, tint, sparkle, phase, period }]: x/y in 0–1 of the sky box,
     r in px at 1×, o = base opacity, tint = a STAR_TINTS role, phase in [0, 1)
     and period in seconds (4–9) for the twinkle. Stops at MAX_ATTEMPTS, so an
     over-packed request returns fewer stars instead of hanging. */
  function starPositions(seed, opts) {
    var o = {};
    var k;
    for (k in SKY_DEFAULTS) o[k] = SKY_DEFAULTS[k];
    for (k in (opts || {})) if (opts[k] !== undefined) o[k] = opts[k];
    var b = o.bounds;
    if (!(o.count >= 0) || Math.floor(o.count) !== o.count) {
      throw new RangeError("Whimsy.starPositions: count must be a non-negative integer, got " + o.count);
    }
    if (!(o.sparkles >= 0)) {
      throw new RangeError("Whimsy.starPositions: sparkles must be >= 0, got " + o.sparkles);
    }
    if (!b || b.length !== 4 || !(b[0] < b[2]) || !(b[1] < b[3])) {
      throw new RangeError("Whimsy.starPositions: bounds must be [x0, y0, x1, y1] with x0 < x1 and y0 < y1, got " + JSON.stringify(b));
    }
    var rand = mulberry32(toSeed(seed));
    var stars = [];
    for (var tries = 0; stars.length < o.count && tries < MAX_ATTEMPTS; tries++) {
      var x = b[0] + (b[2] - b[0]) * rand();
      var y = b[1] + (b[3] - b[1]) * rand();
      var t = (y - b[1]) / (b[3] - b[1]);
      if (rand() > 1 + o.topBias - t) continue;          // thinner toward the bottom
      if (o.clear) {
        var ex = (x - o.clear.cx) / o.clear.rx;
        var ey = (y - o.clear.cy) / o.clear.ry;
        if (ex * ex + ey * ey < 1) continue;               // keep the focal zone clear
      }
      var crowded = false;
      for (var i = 0; i < stars.length && !crowded; i++) {
        crowded = Math.hypot(x - stars[i].x, y - stars[i].y) < o.spacing;
      }
      if (crowded) continue;
      stars.push({
        x: x, y: y,
        r: STAR_SIZES[Math.floor(rand() * STAR_SIZES.length)],
        o: 0.35 + 0.5 * rand(),
        tint: STAR_TINTS[Math.floor(rand() * STAR_TINTS.length)],
        sparkle: false,
        phase: rand(),
        period: 4 + 5 * rand()
      });
    }
    var want = Math.min(o.sparkles, stars.length);
    for (var s = 0, picks = 0; s < want && picks < MAX_SPARKLE_PICKS; picks++) {
      var star = stars[Math.floor(rand() * stars.length)];
      if (star.sparkle) continue;
      star.sparkle = true;
      star.r = SPARKLE_RADIUS;
      s++;
    }
    return stars.map(function (st) {
      return { x: quantize(st.x), y: quantize(st.y), r: st.r, o: quantize(st.o),
               tint: st.tint, sparkle: st.sparkle,
               phase: quantize(st.phase), period: quantize(st.period) };
    });
  }

  // el → cancel() for its pending sky settle, so a re-render re-arms one timer.
  var skySettles = new WeakMap();

  function readInt(v, fallback) {
    var n = parseInt(v, 10);
    return isNaN(n) ? fallback : n;
  }

  /* DOM — render a seeded starfield into a .whimsy-sky element and arm the
     shared settle. Stars are aria-hidden decoration; CSS hides them in light
     mode, so a theme toggle needs no re-render. Idempotent: the same options
     on an already-rendered sky do nothing; different options replace the
     field. opts = { seed?, count?, sparkles?, clear?, loops?, settle? } —
     omitted values read data-whimsy-seed / -stars / -loops / -settle, and
     the seed falls back to SKY_SEED.
     settle: "glacial" (default) | "static" | "none". */
  function starfield(el, opts) {
    if (!el) return;
    opts = opts || {};
    var d = el.dataset;
    var seed = opts.seed != null ? opts.seed : (d.whimsySeed || SKY_SEED);
    var placement = {
      count: opts.count != null ? opts.count : readInt(d.whimsyStars, SKY_DEFAULTS.count),
      sparkles: opts.sparkles,
      clear: opts.clear
    };
    var mode = opts.settle || d.whimsySettle || "glacial";
    var loops = opts.loops != null ? opts.loops : readInt(d.whimsyLoops, 3);
    var signature = JSON.stringify([seed, placement, mode, loops]);
    // Its own flag, not whimsyHydrated: a node marked data-whimsy="sky wave"
    // must still get its wave split (splitWave skips whimsyHydrated nodes).
    if (d.whimsySky === signature) return;

    var stars;
    try {
      stars = starPositions(seed, placement);
    } catch (err) {
      // Bad data-* on a decorative layer must not break the page: say what
      // was wrong and render the default field instead.
      console.warn("Whimsy.starfield: " + err.message + " — rendering the default field.");
      stars = starPositions(SKY_SEED);
    }

    el.classList.add("whimsy-sky");
    // Read the cycle length before writing the stars, so the style read does
    // not force a recalc over freshly inserted nodes.
    var seconds = parseMs(getComputedStyle(el).getPropertyValue("--whimsy-sky-speed")) / 1000;
    var layer = el.querySelector(":scope > .whimsy-sky__stars");
    if (layer) layer.textContent = "";
    else {
      layer = document.createElement("div");
      layer.className = "whimsy-sky__stars";
      layer.setAttribute("aria-hidden", "true");
      el.insertBefore(layer, el.firstChild);
    }
    var batch = document.createDocumentFragment();
    for (var i = 0; i < stars.length; i++) {
      var s = stars[i];
      var span = document.createElement("span");
      span.className = s.sparkle ? "whimsy-star whimsy-star--sparkle" : "whimsy-star";
      span.style.left = (s.x * 100).toFixed(4) + "%";
      span.style.top = (s.y * 100).toFixed(4) + "%";
      span.style.setProperty("--star-r", s.r + "px");
      span.style.setProperty("--star-o", String(s.o));
      span.style.setProperty("--star-tint", "var(--" + s.tint + ")");
      span.style.setProperty("--star-period", s.period.toFixed(3) + "s");
      span.style.setProperty("--d", (-s.phase * s.period).toFixed(3) + "s");
      batch.appendChild(span);
    }
    layer.appendChild(batch);

    // One timer for the whole moment: the sky, its stars, and any .whimsy
    // wordmark inside rest together after `loops` sky cycles.
    var prior = skySettles.get(el);
    if (prior) prior();
    unsettle(el);
    var inner = el.querySelectorAll(".whimsy");
    for (var j = 0; j < inner.length; j++) unsettle(inner[j]);
    if (mode !== "none") {
      skySettles.set(el, scheduleSettle(el, loops, mode,
        { seconds: seconds > 0 ? seconds : 40, group: true }));
    }
    d.whimsySky = signature;
  }

  function hydrate(root) {
    root = root || document;
    var waves = root.querySelectorAll('[data-whimsy~="wave"]');
    for (var i = 0; i < waves.length; i++) {
      // A whimsyCleared node was deliberately turned off (clearEl) — the
      // permanent observer must not re-light it on the next mutation.
      if (waves[i].dataset.whimsyCleared === "1") continue;
      waves[i].classList.add("whimsy", "whimsy--wave");
      splitWave(waves[i]);
    }
    // plain [data-whimsy] (no "wave") just gets the flowing gradient
    var plain = root.querySelectorAll('[data-whimsy=""], [data-whimsy="whimsy"]');
    for (var j = 0; j < plain.length; j++) {
      if (plain[j].dataset.whimsyCleared === "1") continue;
      plain[j].classList.add("whimsy");
    }
    root.querySelectorAll('[data-whimsy~="gild"]').forEach(function (el) { gild(el); });
    root.querySelectorAll('[data-whimsy~="constellation"]').forEach(function (el) { constellation(el); });
    // Skies last: splitWave rewrites textContent, which would wipe a stars
    // layer already inserted into a node marked data-whimsy="sky wave".
    var skies = root.querySelectorAll('[data-whimsy~="sky"]');
    for (var s = 0; s < skies.length; s++) {
      if (skies[s].dataset.whimsyCleared === "1") continue;
      if (skies[s].dataset.whimsySky) continue;
      starfield(skies[s]);
    }
  }

  /* The "ultrathink" gesture. Watch a text input; when its value contains any
     trigger word, ignite the target (default: a sibling [data-whimsy-target],
     else the input itself via .is-whimsical). Fires onIgnite/onClear once per
     edge so callers can run a whimsical operation. */
  function watch(input, opts) {
    if (!input) return function () {};
    opts = opts || {};
    var triggers = (opts.triggers || ["ultrathink", "ultracode"])
      .map(function (t) { return String(t).toLowerCase(); });
    var target = opts.target ||
      (input.closest ? (input.closest("[data-whimsy-scope]") || document)
        .querySelector("[data-whimsy-target]") : null) ||
      input;
    var lit = false;
    var cancelSettle = null;

    function check() {
      var v = (input.value || input.textContent || "").toLowerCase();
      var hit = triggers.some(function (t) { return v.indexOf(t) !== -1; });
      if (hit && !lit) {
        lit = true;
        igniteEl(target);
        target.classList.add("is-whimsical");
        if (opts.loops) cancelSettle = scheduleSettle(target, opts.loops, opts.settle);
        if (opts.onIgnite) opts.onIgnite(target);
      } else if (!hit && lit) {
        lit = false;
        if (cancelSettle) { cancelSettle(); cancelSettle = null; }
        unsettle(target);
        clearEl(target);
        target.classList.remove("is-whimsical");
        if (opts.onClear) opts.onClear(target);
      }
    }
    input.addEventListener("input", check);
    check();
    return function off() { input.removeEventListener("input", check); };
  }

  /* prefers-reduced-motion probe — safe in Node (no matchMedia → false). */
  function prefersReducedMotion() {
    return typeof window !== "undefined" && window.matchMedia
      ? window.matchMedia("(prefers-reduced-motion: reduce)").matches : false;
  }

  /* PURE — parse a CSS <time> value ("800ms" | "1.5s") into ms. NaN if
     unparseable (caller supplies a fallback). Unit-tested. */
  function parseMs(v) {
    if (v == null) return NaN;
    var s = String(v).trim();
    var n = parseFloat(s);
    if (isNaN(n)) return NaN;
    if (/ms$/i.test(s)) return n;
    return /s$/i.test(s) ? n * 1000 : n;
  }

  /* PURE — dissolve phase timeline in ms. reducedMotion collapses to instant.
     opts = { hold?, fade? }. Unit-tested. */
  function dissolveTimeline(opts, reducedMotion) {
    opts = opts || {};
    if (reducedMotion) return { hold: 0, fade: 0, total: 0 };
    var hold = opts.hold != null ? opts.hold : 800;
    var fade = opts.fade != null ? opts.fade : 2000;
    return { hold: hold, fade: fade, total: hold + fade };
  }

  /* Graceful exit: hold (flowing) → opacity fade-out → clear. Reduced-motion
     collapses to an instant clear. opts = { hold?, fade? } — an omitted value
     reads the element's LIVE --whimsy-dissolve-hold / -fade (so a CSS-only
     override on an ancestor scope works with no JS opts object), falling
     back to dissolveTimeline's 800/2000 if that doesn't resolve either.

     An explicit opts.fade pins an INLINE override so the CSS transition-
     duration can never drift from what JS times the clear to. Any in-flight
     chain on `el` is cancelled first (cancelDissolve — drops a stale inline
     override along with the old timers), so a stale override from an
     earlier explicit call can't survive into a later default-fade call and
     let JS clear on 2000ms while CSS is still mid a 5000ms fade — a one-
     frame snap back to solid (the original #85 defect, reintroduced on
     element reuse).

     Returns a cancel() fn. Cancelling ABORTS the exit — timers stop, the
     dissolving class and inline override drop — but does NOT remove
     "whimsy": the element stays/returns to fully lit, it just stops
     counting down.

     Reduced-motion is re-checked when the hold elapses, not just at call
     time — the OS preference can flip mid-hold. Flipping to reduce clears
     immediately instead of still waiting out the fade duration invisible
     (opacity:0) but present in the DOM/a11y tree/layout. */
  function dissolve(el, opts) {
    if (!el) return function () {};
    opts = opts || {};
    cancelDissolve(el);
    if (prefersReducedMotion()) { clearEl(el); return function () {}; }

    var cs = getComputedStyle(el);
    var fadeMs = opts.fade;
    if (fadeMs != null) {
      el.style.setProperty("--whimsy-dissolve-fade", fadeMs + "ms");
    } else {
      var parsedFade = parseMs(cs.getPropertyValue("--whimsy-dissolve-fade"));
      fadeMs = isNaN(parsedFade) ? null : parsedFade;
    }
    var holdMs = opts.hold;
    if (holdMs == null) {
      var parsedHold = parseMs(cs.getPropertyValue("--whimsy-dissolve-hold"));
      holdMs = isNaN(parsedHold) ? null : parsedHold;
    }

    var t = dissolveTimeline({ hold: holdMs, fade: fadeMs }, false);
    var timers = { t1: null, t2: null };
    dissolveTimers.set(el, timers);
    timers.t1 = window.setTimeout(function () {
      // Re-check: the OS preference can flip DURING the hold. If it's now
      // reduce, the CSS media query already kills .whimsy--dissolving's
      // transition (no motion plays either way) — but without this check
      // t2 would still wait the FULL fade before clearing, leaving the
      // element opacity:0 yet present (DOM/a11y tree/layout) for up to
      // --whimsy-dissolve-fade. Clear immediately instead, matching what
      // reduced-motion means everywhere else in this module: instant.
      if (prefersReducedMotion()) { clearEl(el); return; }
      el.classList.add("whimsy--dissolving");
      timers.t2 = window.setTimeout(function () {
        clearEl(el);
      }, t.fade);
    }, t.hold);

    return function cancel() { cancelDissolve(el); };
  }

  /* One-shot whimsy for an operation that just succeeded — dissolves by default.
     celebrate(el, ms)  — back-compat: number = fully-lit hold, then a graceful fade.
     celebrate(el, { hold?, fade?, dissolve? }) — dissolve:false = the old hard clear. */
  function celebrate(el, opts) {
    if (!el) return function () {};
    cancelDissolve(el); // starting fresh — any prior chain on this el is done
    igniteEl(el);
    if (typeof opts === "number") opts = { hold: opts };
    opts = opts || {};
    var hold = opts.hold != null ? opts.hold : 2600;
    if (opts.dissolve === false) {
      var id = window.setTimeout(function () { clearEl(el); }, hold);
      return function () { window.clearTimeout(id); };
    }
    return dissolve(el, { hold: hold, fade: opts.fade });
  }

  /* ── Seasonal greeting ── pure spec + DOM application ──────────────────── */

  // Off-season class token must be a single "whimsy--<word>" class — the
  // observer now re-scans on every DOM mutation (#325), so this validates an
  // attacker-controlled `data-whimsy-greeting-class` on any later-inserted
  // node before it reaches classList.add(). An invalid token (whitespace,
  // wrong prefix) falls back to the default rather than throwing
  // InvalidCharacterError mid-observer-batch, which would otherwise abort
  // hydration for every other node in that batch.
  var WHIMSY_CLASS_RE = /^whimsy--[a-z0-9-]+$/;

  /* PURE — no DOM. Given a date, return the footer-greeting spec for its
     season. June (getMonth() === 5) is Pride: "happy pride" (no trailing
     period — explicit) with always-on vivid flow — intentionally the one view
     that does NOT settle, the single logged exception to Whimsy doctrine #7
     ("whimsy rests"); every other long-lived whimsy still settles. Off-season
     returns the caller's own line + class so every consumer keeps its voice.
     opts.counter is the optional second line; the spec carries it off-season
     only, so June drops it.
     opts = { default?, defaultClass?, counter? }. */
  function greetingFor(date, opts) {
    opts = opts || {};
    var month = (date || new Date()).getMonth(); // 5 === June
    if (month === 5) {
      // Pride wears the FULL-ATTENTION treatment, latched on (the "clementine"
      // combo from Lane-1's whimsy exploration): a per-character faceted
      // gradient (--wave + splitWave), the bob frozen so it reads as flow not
      // bounce (--no-bob), vivid saturation (the "bloom"), and the rainbow
      // underline drawn in permanently (--on). The one view that never settles
      // — doctrine #7's single logged exception. greeting() runs splitWave.
      return { season: "pride", text: "happy pride",
               classes: ["whimsy", "whimsy--wave", "whimsy--no-bob",
                         "whimsy--vivid", "whimsy-underline",
                         "whimsy-underline--on"] };
    }
    // Off-season fallback. The line is the consumer's to set — via the
    // element's inline text or opts.default. Lines that fit the calm glacial
    // drift: "kindness is a choice" (default) or "abide no hatred".
    // (Future idea: rotate one per day/month via a modulus on the date; for
    // now it's a deliberately stable per-surface choice, not a slot machine.)
    var defaultClass = WHIMSY_CLASS_RE.test(opts.defaultClass || "")
      ? opts.defaultClass
      : "whimsy--glacial";
    var spec = { season: "default",
                 text: opts.default || "kindness is a choice",
                 classes: ["whimsy", defaultClass] };
    var counter = String(opts.counter || "").trim();
    if (counter) spec.counter = counter;
    return spec;
  }

  function addClasses(el, classes) {
    for (var i = 0; i < classes.length; i++) el.classList.add(classes[i]);
  }

  /* The greeting with a counter-line (#343): one real <button> holding both
     lines, so its accessible name is always the whole sentence. A press or a
     mouse over it adds .is-finished, which never comes off. Touch also sends
     pointerenter while a finger scrolls past, so touch waits for the click.
     Each line wears the whimsy classes itself: a gradient clipped on the host
     would not follow the second line's opacity. So the host drops "whimsy", and
     clearEl() keeps a data-whimsy host from being lit again. Modifiers the page
     put on the host (whimsy--no-flow) come along. */
  function renderCounter(el, spec) {
    var classes = spec.classes.concat(Array.prototype.filter.call(el.classList, function (c) {
      return WHIMSY_CLASS_RE.test(c);
    }));
    var button = document.createElement("button");
    button.type = "button";
    button.className = "whimsy-counter";
    var line = document.createElement("span");
    line.textContent = spec.text;
    addClasses(line, classes);
    var counter = document.createElement("span");
    counter.className = "whimsy-counter__line";
    counter.textContent = spec.counter;
    addClasses(counter, classes);
    button.appendChild(line);
    button.appendChild(document.createTextNode(" "));
    button.appendChild(counter);

    function finish() { button.classList.add("is-finished"); }
    button.addEventListener("click", finish);
    button.addEventListener("pointerenter", function (e) {
      if (e.pointerType !== "touch") finish();
    });
    clearEl(el);
    el.textContent = "";
    el.appendChild(button);
  }

  /* DOM — scan [data-whimsy-greeting]; the element's inline text IS the
     off-season line (so the markup renders gracefully with JS disabled). Swap
     in the seasonal text + apply the whimsy classes. Idempotent: a done flag
     keeps observe() re-scans from re-reading the swapped text. */
  function greeting(root) {
    root = root || document;
    var els = root.querySelectorAll("[data-whimsy-greeting]");
    for (var i = 0; i < els.length; i++) {
      var el = els[i];
      if (el.dataset.whimsyGreetingDone === "1") continue;
      var spec = greetingFor(new Date(), {
        default: el.textContent.trim(),
        defaultClass: el.dataset.whimsyGreetingClass,
        counter: el.dataset.whimsyGreetingCounter
      });
      // A button inside a link or another button is invalid, so there the
      // greeting stays one plain line.
      if (spec.counter && !el.closest("a, button, summary, label")) {
        renderCounter(el, spec);
        el.dataset.whimsyGreetingDone = "1";
        continue;
      }
      el.textContent = spec.text;
      addClasses(el, spec.classes);
      // A --wave spec needs its text shattered into staggered .whimsy-char
      // cells (per-char faceted gradient) — same hydration data-whimsy="wave"
      // gets. Run AFTER the text is set so splitWave reads the seasonal line.
      if (spec.classes.indexOf("whimsy--wave") !== -1) splitWave(el);
      el.dataset.whimsyGreetingDone = "1";
    }
  }

  // SPA lifecycle — auto-hydrate nodes inserted after first paint. Returns a
  // disconnect fn. Idempotent guards make the re-scan cheap (done nodes skip).
  function observe(root) {
    root = root || document.body;
    hydrate(root);
    greeting(root);
    if (typeof MutationObserver === 'undefined') return function () {};
    var schedule = window.requestAnimationFrame
      ? function (cb) { window.requestAnimationFrame(cb); }
      : function (cb) { window.setTimeout(cb, 0); };
    var scheduled = false;
    var mo = new MutationObserver(function () {
      if (scheduled) return;
      scheduled = true;
      schedule(function () { scheduled = false; hydrate(root); greeting(root); });
    });
    mo.observe(root, { childList: true, subtree: true });
    return function () { mo.disconnect(); };
  }

  /* ── Decode ── scramble a short line, then lock it into words ──────────────
     Display text only, and only on request, never on page load. The real text
     stays in the element, invisible, so it holds the space and screen readers
     never hear the noise. Calling again restarts it. Returns a cancel fn. */
  var NOISE = "abcdefghijklmnopqrstuvwxyz0123456789#%&*+=?";
  var decoding = new WeakMap();

  function decode(el, opts) {
    if (!el) return function () {};
    if (decoding.has(el)) decoding.get(el)();
    var text = el.textContent;
    if (!text.trim() || el.childElementCount || prefersReducedMotion()) return function () {};
    var time = (opts && opts.ms) || 800;
    var real = document.createElement("span");
    var noise = document.createElement("span");
    real.className = "whimsy-decode__text";
    noise.className = "whimsy-decode__noise";
    noise.setAttribute("aria-hidden", "true");
    real.textContent = text;
    el.textContent = "";
    el.classList.add("whimsy-decode");
    el.appendChild(real);
    el.appendChild(noise);

    var began = Date.now();
    function paint() {
      var share = (Date.now() - began) / time;
      if (share >= 1) { finish(); return; }
      var locked = Math.floor(share * text.length);
      noise.textContent = text.slice(0, locked) + text.slice(locked).replace(/\S/g, function () {
        return NOISE.charAt(Math.floor(Math.random() * NOISE.length));
      });
    }
    var id = window.setInterval(paint, 40);
    function finish() {
      window.clearInterval(id);
      decoding.delete(el);
      el.classList.remove("whimsy-decode");
      el.textContent = text;
    }
    decoding.set(el, finish);
    paint();
    return finish;
  }

  /* The gold stop of a .wordmark hops along the word and back. One hop at a
     time. A curve that rises and falls needs ease-out up and ease-in down. */
  var hops = new WeakMap();
  function hop(el) {
    if (!el || !el.animate || prefersReducedMotion()) return;
    if (hops.has(el) && hops.get(el).playState === "running") return;
    var word = document.createRange();
    word.selectNodeContents(el);
    var width = word.getBoundingClientRect().width;
    var height = parseFloat(getComputedStyle(el).fontSize);
    var stops = [0, -width / 2, -width, -width / 2, 0];
    var frames = [];
    stops.forEach(function (x, i) {
      var top = i % 4 ? -height * 0.6 : 0; // on the letters, or home on the line
      frames.push({ transform: "translate(" + x + "px," + top + "px)", easing: "ease-out" });
      if (i < 4) frames.push({ transform: "translate(" + (x + stops[i + 1]) / 2 + "px," + -height * 1.1 + "px)", easing: "ease-in" });
    });
    hops.set(el, el.animate(frames, { duration: 1100, pseudoElement: "::after" }));
  }

  /* A double gold line under a finished checklist. gild(el) reads the
     checkboxes inside; gild(el, true/false) sets it. */
  function gild(el, done) {
    if (!el) return;
    if (done === undefined) {
      done = !!el.querySelector('input[type="checkbox"]') && !el.querySelector('input[type="checkbox"]:not(:checked)');
    }
    el.classList.add("whimsy-gild");
    el.classList.toggle("is-gilded", !!done);
  }

  /* Stars as buttons, joined by gold lines in the order they are pressed.
     Positions are percentages, left to right, so Tab follows the eye. */
  var STARS = [[9, 62], [21, 30], [34, 52], [46, 22], [55, 66], [67, 38], [78, 72], [90, 26]];
  var SVG = "http://www.w3.org/2000/svg";
  var constellations = new WeakMap();
  function constellation(el, opts) {
    if (!el) return null;
    if (constellations.has(el)) return constellations.get(el);
    var stars = (opts && opts.stars) || STARS;
    var svg = document.createElementNS(SVG, "svg");
    svg.setAttribute("class", "whimsy-constellation__lines");
    svg.setAttribute("aria-hidden", "true");
    var last = -1, joined = {};
    function join(a, b) {
      var pair = Math.min(a, b) + "-" + Math.max(a, b);
      if (a < 0 || a === b || joined[pair]) return;
      joined[pair] = true;
      var line = document.createElementNS(SVG, "line");
      [a, b].forEach(function (s, end) {
        line.setAttribute("x" + (end + 1), stars[s][0] + "%");
        line.setAttribute("y" + (end + 1), stars[s][1] + "%");
      });
      line.setAttribute("pathLength", "1");
      svg.appendChild(line);
    }
    var buttons = stars.map(function (at, i) {
      var b = document.createElement("button");
      b.type = "button";
      b.className = "whimsy-constellation__star";
      b.style.left = at[0] + "%";
      b.style.top = at[1] + "%";
      b.setAttribute("aria-label", "Star " + (i + 1));
      b.setAttribute("aria-pressed", "false");
      b.addEventListener("click", function () {
        b.setAttribute("aria-pressed", "true");
        join(last, i);
        last = i;
      });
      return b;
    });
    el.classList.add("whimsy-constellation");
    el.setAttribute("role", "group");
    if (!el.hasAttribute("aria-label") && !el.hasAttribute("aria-labelledby")) el.setAttribute("aria-label", "Stars to join");
    el.replaceChildren.apply(el, [svg].concat(buttons));
    var sky = {
      clear: function () {
        svg.replaceChildren();
        last = -1;
        joined = {};
        buttons.forEach(function (b) { b.setAttribute("aria-pressed", "false"); });
      }
    };
    constellations.set(el, sky);
    return sky;
  }

  // One listener each for every moment on the page, now or later.
  function wireMoments() {
    document.addEventListener("click", function (e) {
      if (!e.target.closest) return;
      hop(e.target.closest('.wordmark[data-whimsy~="hop"]'));
      var clear = e.target.closest("[data-constellation-clear]");
      var sky = clear && constellations.get(document.getElementById(clear.getAttribute("aria-controls")));
      if (sky) sky.clear();
    });
    document.addEventListener("change", function (e) {
      if (e.target.closest) gild(e.target.closest('[data-whimsy~="gild"]'));
    });
  }

  var api = {
    hop: hop,
    gild: gild,
    constellation: constellation,
    decode: decode,
    hydrate: hydrate,
    observe: observe,
    watch: watch,
    celebrate: celebrate,
    dissolve: dissolve,
    dissolveTimeline: dissolveTimeline,
    parseMs: parseMs,
    greeting: greeting,
    greetingFor: greetingFor,
    run: run,
    settle: settle,
    unsettle: unsettle,
    scheduleSettle: scheduleSettle,
    starfield: starfield,
    starPositions: starPositions,
    mulberry32: mulberry32,
    STAR_TINTS: STAR_TINTS.slice(),
    SKY_SEED: SKY_SEED,
    ignite: igniteEl,
    clear: clearEl
  };
  // globalThis === window in a browser (so window.Whimsy works); in Node it
  // lets the unit test import this file and exercise greetingFor.
  if (typeof window !== "undefined") window.Whimsy = api;
  else if (typeof globalThis !== "undefined") globalThis.Whimsy = api;

  // Arms observe() on ready so SPA-mounted [data-whimsy] / [data-whimsy-greeting]
  // nodes hydrate without a manual call (matches the icons/theme autoInit
  // shape — src/artificer-icons.js:231). Declared at IIFE scope, not inside
  // the guard below, so a strict-mode ES5 parser never sees a block-scoped
  // function declaration. observe() itself falls back to a single
  // hydrate()+greeting() pass when MutationObserver is unavailable, so no
  // separate branch is needed here.
  function autoInit() { wireMoments(); observe(document.body); }

  // DOM auto-run — guarded so `import`ing the module in Node (the unit test)
  // doesn't touch a document that isn't there.
  if (typeof document !== "undefined") {
    if (document.readyState === "loading") {
      document.addEventListener("DOMContentLoaded", autoInit);
    } else { autoInit(); }
  }
})();
