// Stripe Checkout wiring + token redemption + manage-subscription button.

import { api, auth } from "./api.js";

export function setupCheckout() {
  const modal = document.getElementById("unlockModal");
  const btnUnlock = document.getElementById("unlockBtn");
  const btnPortal = document.getElementById("manageSubBtn");
  const errEl = document.getElementById("checkoutErr");
  btnUnlock?.addEventListener("click", () => modal.showModal());

  document.querySelectorAll(".checkout-btn").forEach(btn => {
    btn.addEventListener("click", async (e) => {
      e.preventDefault();
      errEl.textContent = "";
      const ok = document.getElementById("age18").checked;
      if (!ok) { errEl.textContent = "Please confirm you are 18+ before continuing."; return; }
      const mode = btn.getAttribute("data-mode");
      try {
        const res = await api.checkout({ mode });
        if (res?.url) location.href = res.url;
      } catch (err) {
        errEl.textContent = err.message || "Checkout failed";
      }
    });
  });

  btnPortal?.addEventListener("click", async () => {
    try {
      const r = await api.portal();
      if (r?.url) location.href = r.url;
    } catch (err) {
      alert(err.message || "Portal failed");
    }
  });

  // Recover-access form (email recovery)
  document.getElementById("recoverForm")?.addEventListener("submit", async (e) => {
    e.preventDefault();
    const errEl2 = document.getElementById("recoverErr");
    errEl2.textContent = "";
    const sid = document.getElementById("recoverSid").value.trim();
    if (!sid.startsWith("cs_")) { errEl2.textContent = "Looks invalid - it should start with cs_"; return; }
    try {
      const r = await fetch(`/api/redeem?session_id=${encodeURIComponent(sid)}`).then(r => r.json());
      if (r.token) {
        auth.token = r.token;
        location.reload();
      } else {
        errEl2.textContent = r.error || "Not found";
      }
    } catch (e) {
      errEl2.textContent = e.message || "Lookup failed";
    }
  });

  // If we just returned from Stripe, claim the token via the success endpoint.
  const params = new URLSearchParams(location.search);
  const sid = params.get("session_id");
  if (sid) claimToken(sid).then(refreshUI);
  else refreshUI();
}

async function claimToken(sessionID) {
  // The redirect lands on /api/checkout/success?session_id=...; the server
  // parses session_id, waits for the webhook, and returns the token.
  // From the browser we can call the same endpoint as a fetch.
  for (let i = 0; i < 12; i++) {
    try {
      const r = await api.checkoutDone(sessionID);
      if (r?._retry) { await new Promise(r => setTimeout(r, 500)); continue; }
      if (r?.token) {
        auth.token = r.token;
        // Strip session_id from URL.
        history.replaceState({}, "", location.pathname);
        return true;
      }
    } catch (e) { /* retry */ }
    await new Promise(r => setTimeout(r, 500));
  }
  return false;
}

function refreshUI() {
  const portal = document.getElementById("manageSubBtn");
  if (auth.has()) {
    document.getElementById("unlockBtn").textContent = "Unlocked";
    document.getElementById("unlockBtn").classList.remove("btn-primary");
    document.getElementById("unlockBtn").classList.add("btn-ghost");
    portal?.classList.remove("hidden");
  }
}
