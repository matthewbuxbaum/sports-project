// Command server is the public-facing API + static-asset server, deployed to
// Cloud Run.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/matthewbuxbaum/sports-project/internal/api"
	"github.com/matthewbuxbaum/sports-project/internal/auth"
	"github.com/matthewbuxbaum/sports-project/internal/config"
	"github.com/matthewbuxbaum/sports-project/internal/payments"
	"github.com/matthewbuxbaum/sports-project/internal/pickofday"
	"github.com/matthewbuxbaum/sports-project/internal/storage"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	cfg, err := config.Load(ctx)
	if err != nil {
		slog.Error("load config", "err", err)
		os.Exit(1)
	}

	store, err := storage.New(ctx, cfg.PrivateBucket, cfg.PublicBucket)
	if err != nil {
		slog.Error("init storage", "err", err)
		os.Exit(1)
	}
	defer store.Close()

	authStore := auth.NewStore(store)
	pay := payments.New(store, authStore, cfg.StripeAPIKey, cfg.StripeWebhookSecret, cfg.AppURL, cfg.PriceDayPassCents, cfg.PriceSubCents)
	pod := pickofday.New(store)

	sports, err := config.LoadSports("config/sports.yaml")
	if err != nil {
		slog.Warn("load sports yaml", "err", err)
	}
	apiSports := make([]api.SportInfo, 0, len(sports))
	for _, s := range sports {
		if !s.Active {
			continue
		}
		apiSports = append(apiSports, api.SportInfo{Key: s.Key, Label: s.Label})
	}

	handler := api.New(api.Config{
		Store:  store,
		Auth:   authStore,
		Stripe: pay,
		POD:    pod,
		Sports: apiSports,
		WebDir: env("WEB_DIR", "web"),
		AppURL: cfg.AppURL,
	})

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		slog.Info("server listening", "addr", srv.Addr, "app_url", cfg.AppURL)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server error", "err", err)
		}
	}()

	<-ctx.Done()
	slog.Info("shutdown signal received")
	shutdownCtx, scancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer scancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("shutdown", "err", err)
	}
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
