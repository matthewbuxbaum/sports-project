// Lightweight HTTP client for our backend. Adds Authorization header
// when a token is in localStorage.

const TOKEN_KEY = "mvp.token";

export const auth = {
  get token() { return localStorage.getItem(TOKEN_KEY) || ""; },
  set token(v) { v ? localStorage.setItem(TOKEN_KEY, v) : localStorage.removeItem(TOKEN_KEY); },
  clear() { localStorage.removeItem(TOKEN_KEY); },
  has() { return !!this.token; },
};

async function http(method, path, body) {
  const headers = { "Content-Type": "application/json" };
  if (auth.token) headers["Authorization"] = `Bearer ${auth.token}`;
  const res = await fetch(path, {
    method,
    headers,
    body: body ? JSON.stringify(body) : undefined,
  });
  if (!res.ok && res.status !== 202) {
    let err = `HTTP ${res.status}`;
    try { const j = await res.json(); if (j.error) err = j.error; } catch {}
    throw new Error(err);
  }
  if (res.status === 202) return { _retry: true };
  if (res.headers.get("content-type")?.includes("json")) return res.json();
  return res.text();
}

export const api = {
  sports:        ()       => http("GET", "/api/sports"),
  odds:          (sport)  => http("GET", `/api/odds?sport=${encodeURIComponent(sport)}`),
  pickOfDay:     (sport)  => http("GET", `/api/pick-of-day?sport=${encodeURIComponent(sport)}`),
  picks:         (sport)  => http("GET", `/api/picks?sport=${encodeURIComponent(sport)}`),
  pick:          (id)     => http("GET", `/api/picks/${encodeURIComponent(id)}`),
  dashboard:     ()       => http("GET", "/api/dashboard"),
  sportDash:     (sport)  => http("GET", `/api/dashboard/sports/${encodeURIComponent(sport)}`),
  checkout:      (body)   => http("POST", "/api/checkout", body),
  checkoutDone:  (sid)    => http("GET", `/api/checkout/success?session_id=${encodeURIComponent(sid)}`),
  portal:        ()       => http("POST", "/api/portal", {}),
};
