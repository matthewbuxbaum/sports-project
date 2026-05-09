package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/matthewbuxbaum/sports-project/internal/auth"
	"github.com/matthewbuxbaum/sports-project/internal/models"
	"github.com/matthewbuxbaum/sports-project/internal/payments"
	"github.com/matthewbuxbaum/sports-project/internal/storage"
)

// Handlers groups HTTP handlers and shares Config.
type Handlers struct{ cfg Config }

// Health is a Cloud Run readiness/liveness probe.
func (h *Handlers) Health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ts": time.Now().UTC()})
}

// ListSports returns the active sports configured for the deployment.
func (h *Handlers) ListSports(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.cfg.Sports)
}

// GetOdds returns the latest odds snapshot for ?sport=foo, read from GCS.
// We serve the most recent file under odds/{sport}/{today}/. If today is empty,
// fall back to yesterday.
func (h *Handlers) GetOdds(w http.ResponseWriter, r *http.Request) {
	sport := r.URL.Query().Get("sport")
	if sport == "" {
		writeJSONErr(w, http.StatusBadRequest, "sport is required")
		return
	}
	now := time.Now().UTC()
	for i := 0; i < 2; i++ {
		day := now.Add(-time.Duration(i) * 24 * time.Hour)
		prefix := "odds/" + sport + "/" + day.Format("2006-01-02") + "/"
		objs, err := h.cfg.Store.ListPrivate(r.Context(), prefix)
		if err != nil {
			writeJSONErr(w, http.StatusInternalServerError, "list failed")
			return
		}
		if len(objs) == 0 {
			continue
		}
		// Pick the lexicographically-largest filename = most recent (HHMM.json).
		latest := objs[0]
		for _, o := range objs {
			if o > latest {
				latest = o
			}
		}
		var raw []models.EventOdds
		if err := h.cfg.Store.GetJSONPrivate(r.Context(), latest, &raw); err != nil {
			writeJSONErr(w, http.StatusInternalServerError, "read failed")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"sport":     sport,
			"snapshot":  latest,
			"events":    raw,
			"generated": time.Now().UTC(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sport":  sport,
		"events": []any{},
		"note":   "no recent snapshot - worker may not have run yet",
	})
}

// GetPickOfDay returns the day's highlight pick for ?sport=foo, fully unlocked.
func (h *Handlers) GetPickOfDay(w http.ResponseWriter, r *http.Request) {
	sport := r.URL.Query().Get("sport")
	if sport == "" {
		writeJSONErr(w, http.StatusBadRequest, "sport is required")
		return
	}
	a, err := h.cfg.POD.Lookup(r.Context(), sport, time.Now().UTC())
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeJSON(w, http.StatusOK, map[string]any{"sport": sport, "pick_of_day": nil})
			return
		}
		writeJSONErr(w, http.StatusInternalServerError, "lookup failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sport": sport, "pick_of_day": a})
}

// Dashboard serves the global rollup file from the public bucket. The frontend
// can also call the public bucket directly via CDN; this endpoint is provided
// for symmetry and to add cache headers / permit per-deployment routing.
func (h *Handlers) Dashboard(w http.ResponseWriter, r *http.Request) {
	var summary models.AccuracySummary
	if err := h.cfg.Store.GetJSONPublic(r.Context(), storage.PathSummary(), &summary); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeJSON(w, http.StatusOK, map[string]any{"empty": true})
			return
		}
		writeJSONErr(w, http.StatusInternalServerError, "read failed")
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=60")
	writeJSON(w, http.StatusOK, summary)
}

// SportDashboard serves /accuracy/sports/{sport}/detail.json.
func (h *Handlers) SportDashboard(w http.ResponseWriter, r *http.Request) {
	sport := chi.URLParam(r, "sport")
	var detail models.SportDetail
	if err := h.cfg.Store.GetJSONPublic(r.Context(), storage.PathSportDetail(sport), &detail); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeJSONErr(w, http.StatusNotFound, "sport not found")
			return
		}
		writeJSONErr(w, http.StatusInternalServerError, "read failed")
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=60")
	writeJSON(w, http.StatusOK, detail)
}

// ListPicks returns picks for ?sport=foo. Free tier gets teasers + Pick of the Day.
// Paid tier (day or sub) gets full analyses.
func (h *Handlers) ListPicks(w http.ResponseWriter, r *http.Request) {
	sport := r.URL.Query().Get("sport")
	if sport == "" {
		writeJSONErr(w, http.StatusBadRequest, "sport is required")
		return
	}
	paid := auth.IsPaid(r.Context())

	// Find the latest odds snapshot to know which event IDs are upcoming.
	now := time.Now().UTC()
	prefix := "odds/" + sport + "/" + now.Format("2006-01-02") + "/"
	objs, err := h.cfg.Store.ListPrivate(r.Context(), prefix)
	if err != nil {
		writeJSONErr(w, http.StatusInternalServerError, "list failed")
		return
	}
	if len(objs) == 0 {
		// Try yesterday.
		prefix = "odds/" + sport + "/" + now.Add(-24*time.Hour).Format("2006-01-02") + "/"
		objs, _ = h.cfg.Store.ListPrivate(r.Context(), prefix)
	}
	if len(objs) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"picks": []any{}})
		return
	}
	latest := objs[0]
	for _, o := range objs {
		if o > latest {
			latest = o
		}
	}
	var events []models.EventOdds
	if err := h.cfg.Store.GetJSONPrivate(r.Context(), latest, &events); err != nil {
		writeJSONErr(w, http.StatusInternalServerError, "read failed")
		return
	}

	// Look up the day's POD so we always unlock it.
	podEvent := ""
	if a, err := h.cfg.POD.Lookup(r.Context(), sport, now); err == nil && a != nil {
		podEvent = a.EventID
	}

	out := make([]map[string]any, 0, len(events))
	for _, ev := range events {
		var a models.Analysis
		if err := h.cfg.Store.GetJSONPrivate(r.Context(), storage.PathAnalysis(ev.ID), &a); err != nil {
			continue
		}
		isPOD := ev.ID == podEvent
		out = append(out, projectAnalysis(ev, a, paid || isPOD, isPOD))
	}
	writeJSON(w, http.StatusOK, map[string]any{"picks": out})
}

// GetPick returns a single pick by event id.
func (h *Handlers) GetPick(w http.ResponseWriter, r *http.Request) {
	eventID := chi.URLParam(r, "event_id")
	var a models.Analysis
	if err := h.cfg.Store.GetJSONPrivate(r.Context(), storage.PathAnalysis(eventID), &a); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeJSONErr(w, http.StatusNotFound, "not found")
			return
		}
		writeJSONErr(w, http.StatusInternalServerError, "read failed")
		return
	}
	paid := auth.IsPaid(r.Context()) || a.PickOfDay
	writeJSON(w, http.StatusOK, projectAnalysis(models.EventOdds{Event: models.Event{ID: a.EventID, Sport: a.Sport}}, a, paid, a.PickOfDay))
}

// projectAnalysis returns the public-friendly view of an analysis: full pick
// details for paid (or pick-of-day), teaser-only for free.
func projectAnalysis(ev models.EventOdds, a models.Analysis, paid, isPOD bool) map[string]any {
	base := map[string]any{
		"event_id":      a.EventID,
		"sport":         a.Sport,
		"home_team":     ev.HomeTeam,
		"away_team":     ev.AwayTeam,
		"commence_time": ev.CommenceTime,
		"generated_at":  a.GeneratedAt,
		"pick_of_day":   isPOD,
		"locked":        !paid,
		"teaser":        a.Teaser,
	}
	if !paid {
		// Surface number of picks but redact selections.
		base["picks_count"] = len(a.Picks)
		return base
	}
	base["picks"] = a.Picks
	base["full_analysis"] = a.FullAnalysis
	base["key_factors"] = a.KeyFactors
	return base
}

// CreateCheckout starts a Stripe Checkout Session.
func (h *Handlers) CreateCheckout(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode  string `json:"mode"`
		Email string `json:"email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONErr(w, http.StatusBadRequest, "bad json")
		return
	}
	mode := payments.CheckoutMode(strings.ToLower(strings.TrimSpace(body.Mode)))
	if mode != payments.ModeDay && mode != payments.ModeSub {
		writeJSONErr(w, http.StatusBadRequest, "mode must be 'day' or 'sub'")
		return
	}
	url, err := h.cfg.Stripe.CreateCheckoutSession(r.Context(), mode, body.Email)
	if err != nil {
		writeJSONErr(w, http.StatusInternalServerError, "stripe error: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": url})
}

// CheckoutSuccess is hit by Stripe redirect after payment. We wait briefly for
// the webhook to record + issue the token, then return it to the browser.
func (h *Handlers) CheckoutSuccess(w http.ResponseWriter, r *http.Request) {
	sid := r.URL.Query().Get("session_id")
	if sid == "" {
		writeJSONErr(w, http.StatusBadRequest, "session_id required")
		return
	}
	// Up to ~6s of polling for the webhook to land.
	for i := 0; i < 12; i++ {
		token, err := h.cfg.Stripe.LookupTokenForSession(r.Context(), sid)
		if err == nil {
			writeJSON(w, http.StatusOK, map[string]string{"token": token})
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	writeJSONErr(w, http.StatusAccepted, "token not yet issued; retry")
}

// Redeem looks up a token by Stripe session id, intended for email-recovery
// links. URL: /api/redeem?session_id=cs_xxx[&email=foo@bar.com]
// We deliberately don't require email match in v1 because Stripe session ids
// are themselves opaque + bound to a single customer, but you can layer on a
// light verification (e.g. last-4-of-payment) by extending Payment.
func (h *Handlers) Redeem(w http.ResponseWriter, r *http.Request) {
	sid := r.URL.Query().Get("session_id")
	if sid == "" {
		writeJSONErr(w, http.StatusBadRequest, "session_id required")
		return
	}
	token, err := h.cfg.Stripe.LookupTokenForSession(r.Context(), sid)
	if err != nil {
		writeJSONErr(w, http.StatusNotFound, "no token for session")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

// CreatePortal returns a Stripe Customer Portal URL for a logged-in subscriber.
// Customer is identified by their currently-active token.
func (h *Handlers) CreatePortal(w http.ResponseWriter, r *http.Request) {
	if !auth.IsPaid(r.Context()) {
		writeJSONErr(w, http.StatusUnauthorized, "must be subscribed")
		return
	}
	// Read the token to find customer_id.
	tok := bearer(r)
	rec, err := h.cfg.Auth.Lookup(r.Context(), tok)
	if err != nil || rec.CustomerID == "" {
		writeJSONErr(w, http.StatusUnauthorized, "no customer")
		return
	}
	url, err := h.cfg.Stripe.CreatePortalSession(r.Context(), rec.CustomerID)
	if err != nil {
		writeJSONErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": url})
}

// StripeWebhook validates + dispatches Stripe events.
func (h *Handlers) StripeWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := payments.ReadWebhookBody(r)
	if err != nil {
		writeJSONErr(w, http.StatusBadRequest, "read body")
		return
	}
	sig := r.Header.Get("Stripe-Signature")
	if err := h.cfg.Stripe.HandleWebhook(r.Context(), body, sig); err != nil {
		writeJSONErr(w, http.StatusBadRequest, "webhook: "+err.Error())
		return
	}
	w.WriteHeader(http.StatusOK)
}

// ----------------------------------------------------------------------
// helpers
// ----------------------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func writeJSONErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	const p = "Bearer "
	if strings.HasPrefix(h, p) {
		return strings.TrimSpace(h[len(p):])
	}
	return ""
}
