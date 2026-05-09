// Entry point. Wires sport tabs, dashboard, picks list, modals, and checkout.

import { api } from "./api.js";
import { loadDashboard } from "./dashboard.js";
import { renderPicks, renderPickOfDay } from "./cards.js";
import { setupCheckout } from "./checkout.js";

const STATE = {
  sports: [],
  active: null,
};

window.addEventListener("DOMContentLoaded", async () => {
  setupCheckout();

  // Load sports + dashboard in parallel.
  const [sports] = await Promise.all([
    api.sports().catch(() => []),
    loadDashboard(api),
  ]);
  STATE.sports = sports || [];
  if (STATE.sports.length === 0) {
    document.getElementById("sportTabs").innerHTML =
      `<div class="px-3 py-2 text-sm text-base-content/50">No sports active right now.</div>`;
    return;
  }

  buildTabs(STATE.sports);
  setActive(STATE.sports[0].key);
});

function buildTabs(list) {
  const tabs = document.getElementById("sportTabs");
  tabs.innerHTML = "";
  for (const s of list) {
    const btn = document.createElement("button");
    btn.className = "tab tab-md whitespace-nowrap";
    btn.role = "tab";
    btn.dataset.tabKey = s.key;
    btn.textContent = s.label || s.key;
    btn.addEventListener("click", () => setActive(s.key));
    tabs.appendChild(btn);
  }
}

async function setActive(sport) {
  STATE.active = sport;
  document.querySelectorAll("#sportTabs .tab").forEach(t => {
    t.classList.toggle("tab-active", t.dataset.tabKey === sport);
  });

  // Pick of the Day for this sport
  const podSection = document.getElementById("podSection");
  const podCard = document.getElementById("podCard");
  podSection.classList.add("hidden");
  podCard.innerHTML = "";

  api.pickOfDay(sport).then(({ pick_of_day }) => {
    if (pick_of_day) {
      podSection.classList.remove("hidden");
      renderPickOfDay(podCard, pick_of_day);
    }
  }).catch(() => {});

  // Picks list
  const list = document.getElementById("picksList");
  list.innerHTML = `<div class="card border border-base-200 bg-base-100 p-6 text-center text-base-content/50 col-span-full">Loading picks...</div>`;
  try {
    const r = await api.picks(sport);
    renderPicks(list, r.picks || []);
    document.getElementById("pickCount").textContent =
      `${(r.picks || []).length} game${(r.picks || []).length === 1 ? "" : "s"}`;
  } catch (e) {
    list.innerHTML = `<div class="card border border-base-200 bg-base-100 p-6 text-center text-error col-span-full">${e.message}</div>`;
  }
}
