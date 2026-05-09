// Command worker is the periodic background job. Run via Cloud Run Job +
// Cloud Scheduler. Pass --once to exit after a single tick (default for Job).
// Pass --mock to use testdata/odds-sample.json instead of hitting the live API.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/matthewbuxbaum/sports-project/internal/agent"
	"github.com/matthewbuxbaum/sports-project/internal/config"
	"github.com/matthewbuxbaum/sports-project/internal/models"
	"github.com/matthewbuxbaum/sports-project/internal/odds"
	"github.com/matthewbuxbaum/sports-project/internal/pickofday"
	"github.com/matthewbuxbaum/sports-project/internal/results"
	"github.com/matthewbuxbaum/sports-project/internal/rollup"
	"github.com/matthewbuxbaum/sports-project/internal/storage"
	"github.com/matthewbuxbaum/sports-project/internal/worker"
)

func main() {
	once := flag.Bool("once", false, "run a single tick then exit (recommended for Cloud Run Job)")
	mock := flag.Bool("mock", false, "use testdata/odds-sample.json instead of hitting the Odds API")
	mockPath := flag.String("mock-path", "testdata/odds-sample.json", "path to mock odds JSON file")
	flag.Parse()

	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	cfg, err := config.Load(ctx)
	if err != nil {
		slog.Error("load config", "err", err)
		os.Exit(1)
	}
	if cfg.MockOdds {
		*mock = true
	}

	store, err := storage.New(ctx, cfg.PrivateBucket, cfg.PublicBucket)
	if err != nil {
		slog.Error("init storage", "err", err)
		os.Exit(1)
	}
	defer store.Close()

	oc := odds.New(cfg.OddsAPIKey, cfg.OddsAPITier)
	rp := results.NewESPN()
	a := agent.New(cfg.AnthropicAPIKey, cfg.AnthropicModel)
	mvp, err := agent.NewMVPAgent(a, store, rp)
	if err != nil {
		slog.Error("agent", "err", err)
		os.Exit(1)
	}
	pod := pickofday.New(store)

	// Build sport metadata for rollups.
	sports, _ := config.LoadSports("config/sports.yaml")
	seasons, _ := config.LoadSeasons("config/seasons.yaml")
	var sportInfos []rollup.SportInfo
	labels := map[string]string{}
	for _, s := range sports {
		labels[s.Key] = s.Label
		info := rollup.SportInfo{Key: s.Key, Label: s.Label}
		if sea, ok := seasons[s.Key]; ok {
			info.CurrentSeason = sea.Current
			info.SeasonStart = sea.Start
		}
		sportInfos = append(sportInfos, info)
	}
	rb := rollup.New(store, sportInfos)

	w := &worker.Worker{
		Store:       store,
		Odds:        oc,
		Results:     rp,
		Agent:       mvp,
		POD:         pod,
		Rollup:      rb,
		Sports:      cfg.ActiveSports,
		Markets:     cfg.ActiveMarkets,
		Region:      cfg.ActiveRegion,
		SportLabels: labels,
	}

	if *mock {
		var raw []models.EventOdds
		bts, err := os.ReadFile(*mockPath)
		if err != nil {
			slog.Error("read mock", "err", err)
			os.Exit(1)
		}
		if err := json.Unmarshal(bts, &raw); err != nil {
			slog.Error("parse mock", "err", err)
			os.Exit(1)
		}
		w.MockSnapshots = raw
		slog.Info("mock mode", "events", len(raw))
	}

	if *once {
		if err := w.Tick(ctx); err != nil {
			slog.Error("tick", "err", err)
			os.Exit(1)
		}
		return
	}

	interval := time.Duration(cfg.PollIntervalMin) * time.Minute
	if interval == 0 {
		interval = 6 * time.Hour
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	if err := w.Tick(ctx); err != nil {
		slog.Error("first tick", "err", err)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := w.Tick(ctx); err != nil {
				slog.Error("tick", "err", err)
			}
		}
	}
}
