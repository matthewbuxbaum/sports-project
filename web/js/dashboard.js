// Dashboard renderer: stats, sparkline, by-sport mini cards.

import { sparkline, counterRoll } from "./visualizations.js";

const PUBLIC_BASE = window.__PUBLIC_BUCKET__
  ? `https://storage.googleapis.com/${window.__PUBLIC_BUCKET__}`
  : null;

export async function loadDashboard(api) {
  let summary = null;
  // Try API first; fall back to public bucket if available (faster, CDN-cached).
  try {
    summary = await api.dashboard();
  } catch {
    if (PUBLIC_BASE) {
      try { summary = await fetch(`${PUBLIC_BASE}/accuracy/summary.json`).then(r => r.json()); } catch {}
    }
  }
  if (!summary || summary.empty) {
    document.querySelectorAll("[data-stat]").forEach(el => el.textContent = "-");
    document.getElementById("dashUpdated").textContent = "";
    return;
  }

  // Big stats
  const totals = summary.totals || {};
  const pcts = {
    last_3d:  totals.last_3d?.pct ?? 0,
    last_7d:  totals.last_7d?.pct ?? 0,
    last_30d: totals.last_30d?.pct ?? 0,
    all_time: totals.all_time?.pct ?? 0,
  };
  for (const [k, v] of Object.entries(pcts)) {
    const el = document.querySelector(`[data-stat="${k}"]`);
    if (el) counterRoll(el, v);
    const rec = document.querySelector(`[data-record="${k}"]`);
    if (rec) {
      const w = totals[k]?.w ?? 0, l = totals[k]?.l ?? 0, p = totals[k]?.p ?? 0;
      rec.textContent = `${w}-${l}${p > 0 ? `-${p}` : ""}`;
    }
  }

  // Updated stamp
  const upd = document.getElementById("dashUpdated");
  if (upd) {
    const t = new Date(summary.generated_at);
    upd.textContent = `updated ${t.toLocaleString()}`;
  }

  // Sparkline (90 days from history/daily)
  await loadSparkline();

  // By-sport mini cards
  renderBySport(summary.by_sport || {});
}

async function loadSparkline() {
  if (!PUBLIC_BASE) return; // sparkline only loads if public bucket reachable
  const days = 90;
  const today = new Date();
  const requests = [];
  for (let i = 0; i < days; i++) {
    const d = new Date(today.getTime() - i * 86400000);
    const ymd = d.toISOString().slice(0, 10);
    requests.push(
      fetch(`${PUBLIC_BASE}/accuracy/history/daily/${ymd}.json`)
        .then(r => r.ok ? r.json() : null)
        .catch(() => null)
        .then(j => ({ date: ymd, j }))
    );
  }
  const results = (await Promise.all(requests))
    .reverse()
    .map(({ j }) => j ? { pct: j.stats?.pct ?? 0, n: j.stats?.n ?? 0 } : null)
    .filter(Boolean);
  sparkline(document.getElementById("sparkline"), results);
}

function renderBySport(bySport) {
  const root = document.getElementById("bySport");
  if (!root) return;
  root.innerHTML = "";
  for (const [key, rollup] of Object.entries(bySport)) {
    const w = rollup.windows?.season || rollup.windows?.all_time || {};
    const card = document.createElement("button");
    card.className = "card border border-base-200 bg-base-100 p-3 text-left hover:border-primary";
    card.innerHTML = `
      <div class="flex items-center justify-between">
        <span class="font-medium">${rollup.label || key}</span>
        <span class="badge badge-ghost badge-sm">${(w.pct ?? 0).toFixed(1)}%</span>
      </div>
      <div class="text-xs text-base-content/60 mt-1">${w.w ?? 0}-${w.l ?? 0}${(w.p ?? 0) ? `-${w.p}` : ""} on ${w.n ?? 0} graded</div>
    `;
    card.addEventListener("click", () => {
      // Switch to that sport tab.
      const tab = document.querySelector(`[data-tab-key="${key}"]`);
      if (tab) tab.click();
    });
    root.appendChild(card);
  }
}
