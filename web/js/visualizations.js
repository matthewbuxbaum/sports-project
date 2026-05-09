// Inline-SVG + vanilla-JS visual components, theme-aware via daisyUI CSS vars.
// Exports:
//   sparkline(el, points)         90-day accuracy trend
//   confidenceBar(el, value)      animated 0..1 bar
//   counterRoll(el, value)        roll a number to a new value over ~700ms
//   movementChart(el, snapshots)  line-movement over time for a single market
//   tooltip(el, html)             daisyUI tooltip-style popover

// ---------- helpers ----------
function svgEl(tag, attrs = {}) {
  const ns = "http://www.w3.org/2000/svg";
  const e = document.createElementNS(ns, tag);
  for (const k in attrs) e.setAttribute(k, attrs[k]);
  return e;
}

function tokenColor(name) {
  // Daisyui injects oklch(...) variables on :root. Use them via CSS, not JS.
  // We return a CSS custom-property reference suitable for `stroke`/`fill`.
  return `oklch(var(--${name}))`;
}

// ---------- sparkline ----------
export function sparkline(el, points) {
  if (!el) return;
  el.innerHTML = "";
  if (!points || points.length < 2) {
    el.innerHTML = `<div class="h-full flex items-center justify-center text-xs text-base-content/40">no data yet</div>`;
    return;
  }
  const w = 480, h = 96, pad = 6;
  const xs = points.map((_, i) => i);
  const ys = points.map(p => p.pct ?? 0);
  const minY = Math.min(...ys, 50);
  const maxY = Math.max(...ys, 60);
  const sx = i => pad + (i / (xs.length - 1)) * (w - 2 * pad);
  const sy = v => h - pad - ((v - minY) / Math.max(0.0001, maxY - minY)) * (h - 2 * pad);

  const svg = svgEl("svg", { viewBox: `0 0 ${w} ${h}`, preserveAspectRatio: "none" });

  // Reference 50% line
  const ref50 = svgEl("line", {
    x1: pad, x2: w - pad, y1: sy(50), y2: sy(50),
    stroke: tokenColor("bc"), "stroke-width": 1, "stroke-dasharray": "3 3", opacity: "0.25",
  });
  svg.appendChild(ref50);

  // Filled area
  let d = `M ${sx(0)} ${h - pad}`;
  ys.forEach((v, i) => { d += ` L ${sx(i)} ${sy(v)}`; });
  d += ` L ${sx(xs.length - 1)} ${h - pad} Z`;
  const area = svgEl("path", { d, fill: tokenColor("p"), opacity: "0.15" });
  svg.appendChild(area);

  // Stroke
  let dl = `M ${sx(0)} ${sy(ys[0])}`;
  ys.forEach((v, i) => { if (i > 0) dl += ` L ${sx(i)} ${sy(v)}`; });
  const path = svgEl("path", { d: dl, fill: "none", stroke: tokenColor("p"), "stroke-width": 2, "stroke-linecap": "round" });
  svg.appendChild(path);

  // End dot
  const last = svgEl("circle", { cx: sx(xs.length - 1), cy: sy(ys[ys.length - 1]), r: 3, fill: tokenColor("p") });
  svg.appendChild(last);

  el.appendChild(svg);
}

// ---------- confidence bar ----------
export function confidenceBar(el, value) {
  if (!el) return;
  el.innerHTML = `<span style="width:0%"></span>`;
  requestAnimationFrame(() => {
    const span = el.querySelector("span");
    span.style.width = `${Math.max(0, Math.min(1, value)) * 100}%`;
  });
}

// ---------- counter roll ----------
export function counterRoll(el, target, { duration = 700, suffix = "%" } = {}) {
  if (!el) return;
  const from = parseFloat(el.dataset.value || "0") || 0;
  const start = performance.now();
  function step(t) {
    const k = Math.min(1, (t - start) / duration);
    const eased = 1 - Math.pow(1 - k, 3);
    const v = from + (target - from) * eased;
    el.textContent = `${v.toFixed(1)}${suffix}`;
    if (k < 1) requestAnimationFrame(step);
    else el.dataset.value = String(target);
  }
  requestAnimationFrame(step);
}

// ---------- line-movement chart ----------
export function movementChart(el, snapshots) {
  if (!el) return;
  el.innerHTML = "";
  if (!snapshots || snapshots.length < 2) {
    el.innerHTML = `<div class="text-xs text-base-content/40 p-2">No line movement yet.</div>`;
    return;
  }
  // Group by outcome name; plot each as its own line.
  const byOutcome = {};
  for (const s of snapshots) {
    const k = `${s.market}/${s.outcome}`;
    (byOutcome[k] ||= []).push(s);
  }
  const w = 480, h = 160, pad = 28;
  const all = Object.values(byOutcome).flat();
  const ts = all.map(s => +new Date(s.time));
  const t0 = Math.min(...ts), t1 = Math.max(...ts);
  // Use price (American odds) for h2h, point for spreads/totals.
  const isPoint = !!all[0].point;
  const vs = all.map(s => isPoint ? s.point : s.price);
  const v0 = Math.min(...vs), v1 = Math.max(...vs);
  const sx = t => pad + ((t - t0) / Math.max(1, t1 - t0)) * (w - 2 * pad);
  const sy = v => h - pad - ((v - v0) / Math.max(0.001, v1 - v0)) * (h - 2 * pad);

  const svg = svgEl("svg", { viewBox: `0 0 ${w} ${h}`, preserveAspectRatio: "none" });

  // Y axis labels
  for (const v of [v0, (v0 + v1) / 2, v1]) {
    svg.appendChild(svgEl("text", {
      x: 4, y: sy(v) + 4,
      "font-size": 10, fill: tokenColor("bc"), opacity: "0.5",
    })).textContent = isPoint ? v.toFixed(1) : Math.round(v);
  }

  const palette = ["p", "a", "s"];
  let i = 0;
  for (const [label, series] of Object.entries(byOutcome)) {
    const color = tokenColor(palette[i++ % palette.length]);
    series.sort((a, b) => +new Date(a.time) - +new Date(b.time));
    let d = "";
    series.forEach((s, k) => {
      const x = sx(+new Date(s.time));
      const y = sy(isPoint ? s.point : s.price);
      d += (k === 0 ? `M ${x} ${y}` : ` L ${x} ${y}`);
    });
    svg.appendChild(svgEl("path", { d, fill: "none", stroke: color, "stroke-width": 2 }));
    // Label at end of line
    const last = series[series.length - 1];
    const lx = sx(+new Date(last.time));
    const ly = sy(isPoint ? last.point : last.price);
    const txt = svgEl("text", { x: lx + 4, y: ly + 4, "font-size": 10, fill: color });
    txt.textContent = label;
    svg.appendChild(txt);
  }

  el.appendChild(svg);
}

// ---------- concept tooltip ----------
export function attachTooltip(triggerEl, html) {
  if (!triggerEl) return;
  triggerEl.classList.add("tooltip", "tooltip-bottom");
  triggerEl.setAttribute("data-tip", html);
}
