/* Cloud/DevOps Portfolio — motion & telemetry.
   Sparse, purposeful motion: the gate readouts stream their checks when scrolled
   into view (the signature element). Everything degrades to static under
   prefers-reduced-motion. */
(function () {
  "use strict";
  var reduce = window.matchMedia("(prefers-reduced-motion: reduce)").matches;

  // --- sparklines in the hero instrument gauges (built via DOM, no innerHTML) ---
  document.querySelectorAll("[data-spark]").forEach(function (el, gi) {
    for (var i = 0; i < 16; i++) {
      // smooth, deterministic bars (no RNG so it renders identically every load)
      var h = 28 + Math.round(58 * Math.abs(Math.sin((i + gi * 4) * 0.7)));
      var bar = document.createElement("i");
      bar.style.height = h + "%";
      el.appendChild(bar);
    }
  });

  // --- reveal-on-scroll ---
  function revealAll() {
    document.querySelectorAll(".reveal").forEach(function (el) { el.classList.add("in"); });
  }
  if (reduce || !("IntersectionObserver" in window)) {
    revealAll();
  } else {
    var revealObs = new IntersectionObserver(function (entries) {
      entries.forEach(function (e) {
        if (e.isIntersecting) { e.target.classList.add("in"); revealObs.unobserve(e.target); }
      });
    }, { threshold: 0.12, rootMargin: "0px 0px -8% 0px" });
    document.querySelectorAll(".reveal").forEach(function (el) { revealObs.observe(el); });
  }

  // --- gate readouts: stream the checks line-by-line when in view ---
  function lightGate(gate) {
    var lines = gate.querySelectorAll(".gate__line, .gate__result");
    lines.forEach(function (ln, i) { ln.style.animationDelay = (i * 0.17).toFixed(2) + "s"; });
    gate.classList.add("is-live");
  }
  if (reduce || !("IntersectionObserver" in window)) {
    document.querySelectorAll("[data-gate]").forEach(function (g) { g.classList.add("is-live"); });
  } else {
    var gateObs = new IntersectionObserver(function (entries) {
      entries.forEach(function (e) {
        if (e.isIntersecting) { lightGate(e.target); gateObs.unobserve(e.target); }
      });
    }, { threshold: 0.3 });
    document.querySelectorAll("[data-gate]").forEach(function (g) { gateObs.observe(g); });
  }

  // --- hero pulse: nudge the telemetry polyline so it reads "live" ---
  if (!reduce) {
    var pulse = document.getElementById("pulse");
    if (pulse) {
      var base = "0,9 18,9 24,3 30,15 36,9 60,9 66,5 72,13 78,9 120,9";
      var alt  = "0,9 30,9 36,4 42,14 48,9 78,9 84,6 90,12 96,9 120,9";
      var on = false;
      setInterval(function () { pulse.setAttribute("points", on ? base : alt); on = !on; }, 1400);
    }
  }
})();
