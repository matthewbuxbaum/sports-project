// Package worker contains the periodic loop that fetches odds, runs the agent,
// settles completed events, and rebuilds the public accuracy rollup.
package worker

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/matthewbuxbaum/sports-project/internal/agent"
	"github.com/matthewbuxbaum/sports-project/internal/models"
	"github.com/matthewbuxbaum/sports-project/internal/odds"
	"github.com/matthewbuxbaum/sports-project/internal/pickofday"
	"github.com/matthewbuxbaum/sports-project/internal/results"
	"github.com/matthewbuxbaum/sports-project/internal/rollup"
	"github.com/matthewbuxbaum/sports-project/internal/settle"
	"github.com/matthewbuxbaum/sports-project/internal/storage"
)

// Worker bundles the dependencies of one tick.
type Worker struct {
	Store   *storage.Store
	Odds    *odds.Client
	Results results.Provider
	Agent   *agent.MVPAgent
	POD     *pickofday.Selector
	Rollup  *rollup.Builder

	Sports        []string
	Markets       []string
	Region        string
	SportLabels   map[string]string
	MockSnapshots []models.EventOdds
}

// Tick runs one full cycle.
func (w *Worker) Tick(ctx context.Context) error {
	now := time.Now().UTC()
	slog.Info("worker tick start", "sports", w.Sports, "markets", w.Markets)

	for _, sport := range w.Sports {
		if err := w.tickSport(ctx, now, sport); err != nil {
			slog.Error("tick sport", "sport", sport, "err", err)
		}
	}

	// Pick of the day across sports.
	if _, err := w.POD.Run(ctx, now, w.Sports); err != nil {
		slog.Error("pick of day", "err", err)
	}

	// Rebuild public accuracy rollups.
	if err := w.Rollup.Rebuild(ctx, now); err != nil {
		slog.Error("rebuild rollup", "err", err)
	}

	rem, used, last := w.Odds.Quota()
	slog.Info("worker tick done", "odds_quota_remaining", rem, "odds_used", used, "last_call_cost", last)
	return nil
}

func (w *Worker) tickSport(ctx context.Context, now time.Time, sport string) error {
	// 1. Fetch live odds (or use mock).
	var events []models.EventOdds
	var err error
	if len(w.MockSnapshots) > 0 {
		events = filterMock(w.MockSnapshots, sport)
	} else {
		events, err = w.Odds.GetOdds(ctx, odds.OddsParams{
			Sport:   sport,
			Regions: []string{w.Region},
			Markets: w.Markets,
		})
		if err != nil {
			return err
		}
	}

	// 2. Persist snapshot.
	if err := w.Store.PutJSONPrivate(ctx, storage.PathOddsSnapshot(sport, now), events); err != nil {
		slog.Error("save snapshot", "err", err)
	}

	// 3. Run agent on any event without an analysis (or with stale analysis).
	for _, ev := range events {
		needs, err := w.needsAnalysis(ctx, ev)
		if err != nil {
			slog.Error("needs analysis", "event", ev.ID, "err", err)
			continue
		}
		if !needs {
			continue
		}
		label := w.SportLabels[sport]
		if label == "" {
			label = sport
		}
		a, err := w.Agent.Analyze(ctx, ev, label)
		if err != nil {
			slog.Error("agent analyze", "event", ev.ID, "err", err)
			continue
		}
		if err := w.Store.PutJSONPrivate(ctx, storage.PathAnalysis(ev.ID), a); err != nil {
			slog.Error("save analysis", "event", ev.ID, "err", err)
		}
	}

	// 4. Settle completed events using ESPN scores (free) + Odds-API fallback for last 3 days.
	if err := w.settleCompleted(ctx, sport, now); err != nil {
		slog.Error("settle", "sport", sport, "err", err)
	}
	return nil
}

func (w *Worker) needsAnalysis(ctx context.Context, ev models.EventOdds) (bool, error) {
	exists, err := w.Store.Exists(ctx, storage.PathAnalysis(ev.ID))
	if err != nil {
		return false, err
	}
	if !exists {
		return true, nil
	}
	var a models.Analysis
	if err := w.Store.GetJSONPrivate(ctx, storage.PathAnalysis(ev.ID), &a); err != nil {
		return true, nil
	}
	// Re-analyze if it's been > 12h since the last analysis and the event is
	// still upcoming.
	if time.Since(a.GeneratedAt) > 12*time.Hour && time.Until(ev.CommenceTime) > 0 {
		return true, nil
	}
	return false, nil
}

func (w *Worker) settleCompleted(ctx context.Context, sport string, now time.Time) error {
	// Last 3 days from Odds API (cheap, 1 request).
	scoreList, err := w.Odds.GetScores(ctx, sport, 3)
	if err != nil {
		// Don't fail the whole tick.
		slog.Error("scores", "sport", sport, "err", err)
	}

	// Index by event id.
	scoreByID := map[string]models.GameScore{}
	for _, s := range scoreList {
		scoreByID[s.EventID] = s
	}

	// Walk picks/ for any pending picks in this sport.
	names, err := w.Store.ListPrivate(ctx, "picks/")
	if err != nil {
		return err
	}
	for _, name := range names {
		var sp models.SettledPick
		if err := w.Store.GetJSONPrivate(ctx, name, &sp); err != nil {
			continue
		}
		if sp.Result != models.ResultPending && sp.Result != "" {
			continue
		}
		if sp.Sport != sport {
			continue
		}
		score, ok := scoreByID[sp.EventID]
		if !ok {
			continue
		}
		sp.Result = settle.Pick(models.Pick{Market: sp.Market, Selection: sp.Selection, Point: sp.Point}, score)
		if sp.Result == models.ResultPending {
			continue
		}
		sp.HomeScore = score.HomeScore
		sp.AwayScore = score.AwayScore
		sp.SettledAt = now
		if err := w.Store.PutJSONPrivate(ctx, name, sp); err != nil {
			slog.Error("save settled", "name", name, "err", err)
		}
	}

	// New analyses also need their picks copied to picks/ so we can settle them
	// later. We do this at analysis time (in the agent path), but as a safety
	// net, ensure picks/ exists for any analysis whose event finished today.
	if err := w.snapshotPicksFromAnalyses(ctx, sport, now); err != nil {
		slog.Error("snapshot picks", "err", err)
	}
	return nil
}

// snapshotPicksFromAnalyses copies fresh analysis picks into picks/ as Pending,
// so the settler can find them when scores arrive.
func (w *Worker) snapshotPicksFromAnalyses(ctx context.Context, sport string, now time.Time) error {
	names, err := w.Store.ListPrivate(ctx, "analyses/odds/")
	if err != nil {
		return err
	}
	for _, name := range names {
		var a models.Analysis
		if err := w.Store.GetJSONPrivate(ctx, name, &a); err != nil {
			if errors.Is(err, storage.ErrNotFound) {
				continue
			}
			continue
		}
		if a.Sport != sport {
			continue
		}
		for _, p := range a.Picks {
			path := storage.PathSettledPick(a.EventID, string(p.Market))
			ok, _ := w.Store.Exists(ctx, path)
			if ok {
				continue
			}
			sp := models.SettledPick{
				EventID:    a.EventID,
				Sport:      a.Sport,
				Market:     p.Market,
				Selection:  p.Selection,
				Point:      p.Point,
				Confidence: p.Confidence,
				Result:     models.ResultPending,
				SettledAt:  time.Time{},
			}
			if err := w.Store.PutJSONPrivate(ctx, path, sp); err != nil {
				slog.Error("save pending pick", "err", err)
			}
		}
	}
	return nil
}

func filterMock(events []models.EventOdds, sport string) []models.EventOdds {
	if sport == "" {
		return events
	}
	out := events[:0]
	for _, e := range events {
		if e.Sport == sport || e.Sport == "" {
			c := e
			c.Sport = sport
			out = append(out, c)
		}
	}
	cp := make([]models.EventOdds, len(out))
	copy(cp, out)
	return cp
}
