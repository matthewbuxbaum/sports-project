// Pick card rendering (locked, unlocked, pick-of-day).

import { confidenceBar, movementChart } from "./visualizations.js";

export function renderPicks(listEl, picks, { onCardClick } = {}) {
  listEl.innerHTML = "";
  if (!picks || picks.length === 0) {
    listEl.innerHTML = `<div class="card border border-base-200 bg-base-100 p-6 text-center text-base-content/50 col-span-full">
      No picks for this slate yet. Check back closer to game time.
    </div>`;
    return;
  }
  for (const p of picks) listEl.appendChild(buildCard(p, onCardClick));
}

function buildCard(p, onClick) {
  const wrap = document.createElement("div");
  wrap.className = "pick-card card relative";

  const matchup = `${p.away_team || "Away"} @ ${p.home_team || "Home"}`;
  const time = p.commence_time ? new Date(p.commence_time).toLocaleString([], {
    weekday: "short", month: "short", day: "numeric", hour: "numeric", minute: "2-digit"
  }) : "";

  if (p.pick_of_day) {
    wrap.classList.add("ring-2", "ring-warning/50");
  }

  const top = `
    <div class="card-body gap-2">
      <div class="flex items-center justify-between gap-2">
        <div class="text-xs text-base-content/60">${time}</div>
        ${p.pick_of_day ? `<span class="badge badge-warning badge-sm">Pick of the Day</span>` : ""}
      </div>
      <div class="font-semibold leading-tight">${matchup}</div>
      <div class="text-xs text-base-content/60 italic">"${escape(p.teaser || "Analysis pending...")}"</div>
  `;

  let body = "";
  if (p.locked) {
    body = `
      <div class="flex items-center justify-between mt-1">
        <span class="badge badge-ghost">${p.picks_count || 0} markets analyzed</span>
        <button class="btn btn-primary btn-sm" data-unlock>Unlock - $2</button>
      </div>
    `;
  } else if (Array.isArray(p.picks) && p.picks.length) {
    body = renderUnlockedBody(p);
  }

  wrap.innerHTML = top + body + `</div>`;

  if (p.locked) {
    const btn = wrap.querySelector("[data-unlock]");
    if (btn) btn.addEventListener("click", (e) => {
      e.stopPropagation();
      document.getElementById("unlockModal")?.showModal();
    });
  }
  if (onClick) wrap.addEventListener("click", () => onClick(p));
  return wrap;
}

function renderUnlockedBody(p) {
  const parts = p.picks.map(pk => {
    const sel = pk.point ? `${pk.selection} ${signed(pk.point)}` : pk.selection;
    return `
      <li class="flex items-center justify-between gap-3 py-1">
        <div class="text-sm">
          <span class="badge badge-ghost badge-sm uppercase">${pk.market}</span>
          <span class="ml-1 font-medium">${escape(sel)}</span>
          <span class="text-base-content/50 text-xs ml-1">@ ${pk.price > 0 ? "+" : ""}${pk.price} (${pk.book})</span>
        </div>
        <div class="w-28">
          <div class="text-[10px] text-base-content/50 text-right mb-0.5">${(pk.confidence * 100).toFixed(0)}%</div>
          <div class="conf-bar"><span data-bar="${pk.confidence}"></span></div>
        </div>
      </li>
    `;
  }).join("");

  // We render the bars in a microtask so the width transition fires.
  setTimeout(() => {
    document.querySelectorAll(".conf-bar [data-bar]").forEach(el => {
      const v = parseFloat(el.getAttribute("data-bar"));
      confidenceBar(el.parentElement, v);
    });
  }, 0);

  return `
    <ul class="divide-y divide-base-200">${parts}</ul>
    ${p.full_analysis ? `<details class="collapse collapse-arrow bg-base-200 mt-2">
      <summary class="collapse-title text-sm font-medium">Full analysis</summary>
      <div class="collapse-content text-sm prose prose-sm">${markdown(p.full_analysis)}</div>
    </details>` : ""}
    ${(p.key_factors && p.key_factors.length) ? `
      <ul class="text-xs text-base-content/70 list-disc pl-5 mt-2 space-y-0.5">
        ${p.key_factors.map(k => `<li>${escape(k)}</li>`).join("")}
      </ul>` : ""}
  `;
}

export function renderPickOfDay(el, pod) {
  el.innerHTML = "";
  if (!pod || !pod.event_id) return;
  // PoD comes from /api/pick-of-day as the full Analysis. Wrap it like an
  // unlocked card.
  const card = {
    event_id: pod.event_id,
    sport: pod.sport,
    away_team: pod.away_team,
    home_team: pod.home_team,
    commence_time: pod.commence_time,
    teaser: pod.teaser,
    full_analysis: pod.full_analysis,
    key_factors: pod.key_factors,
    picks: pod.picks,
    locked: false,
    pick_of_day: true,
  };
  el.appendChild(buildCard(card, null));
}

// Helpers
function escape(s) { return String(s ?? "").replace(/[&<>"']/g, c => ({"&":"&amp;","<":"&lt;",">":"&gt;","\"":"&quot;","'":"&#39;"}[c])); }
function signed(n) { return (n > 0 ? "+" : "") + n; }
function markdown(s) {
  // Tiny MD: paragraphs + bold + italic + line breaks. No deps.
  return escape(s)
    .replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>")
    .replace(/\*([^*]+)\*/g, "<em>$1</em>")
    .replace(/\n\n+/g, "</p><p>")
    .replace(/^/, "<p>") + "</p>";
}

export { movementChart };
