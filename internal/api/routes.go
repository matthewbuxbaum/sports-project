// Package api wires HTTP handlers and routes for the public + paid API.
package api

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"

	"github.com/matthewbuxbaum/sports-project/internal/auth"
	"github.com/matthewbuxbaum/sports-project/internal/payments"
	"github.com/matthewbuxbaum/sports-project/internal/pickofday"
	"github.com/matthewbuxbaum/sports-project/internal/storage"
)

// Config bundles dependencies the handlers need.
type Config struct {
	Store     *storage.Store
	Auth      *auth.Store
	Stripe    *payments.Service
	POD       *pickofday.Selector
	Sports    []SportInfo
	WebDir    string // path to frontend static files (web/)
	AppURL    string
	Min18Acks bool // unused stub for compliance
}

// SportInfo is what the /api/sports endpoint serves.
type SportInfo struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

// New returns a configured chi router.
func New(c Config) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	r.Use(middleware.Timeout(30 * time.Second))
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   []string{"*"},
		AllowedMethods:   []string{"GET", "POST", "OPTIONS"},
		AllowedHeaders:   []string{"Authorization", "Content-Type"},
		ExposedHeaders:   []string{"Content-Length"},
		AllowCredentials: false,
		MaxAge:           300,
	}))

	h := &Handlers{cfg: c}

	r.Get("/healthz", h.Health)

	r.Route("/api", func(r chi.Router) {
		r.Use(GeoBlockMiddleware())
		r.Use(auth.Middleware(c.Auth))

		// Public
		r.Get("/sports", h.ListSports)
		r.Get("/odds", h.GetOdds)
		r.Get("/pick-of-day", h.GetPickOfDay)
		r.Get("/dashboard", h.Dashboard)
		r.Get("/dashboard/sports/{sport}", h.SportDashboard)

		// Gated (returns teaser for free, full for paid)
		r.Get("/picks", h.ListPicks)
		r.Get("/picks/{event_id}", h.GetPick)

		// Auth + payments
		r.Post("/checkout", h.CreateCheckout)
		r.Get("/checkout/success", h.CheckoutSuccess)
		r.Get("/redeem", h.Redeem) // recovery link from email or saved URL
		r.Post("/portal", h.CreatePortal)
		r.Post("/webhooks/stripe", h.StripeWebhook) // signature-verified, NOT gated by tier middleware in practice
	})

	// Static frontend at /
	if c.WebDir != "" {
		fs := http.FileServer(http.Dir(c.WebDir))
		r.Handle("/*", fs)
	}

	return r
}
