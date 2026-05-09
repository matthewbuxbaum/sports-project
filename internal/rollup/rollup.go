// Package rollup builds the public accuracy snapshots from settled picks.
// Output goes to gs://sports-project-public/accuracy/{summary,sports/X/detail,history/daily/Y}.json
package rollup

import (
	"context"
	"errors"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/matthewbuxbaum/sports-project/internal/models"
	"github.com/matthewbuxbaum/sports-project/internal/storage"
)

// SportInfo holds display metadata for a sport (label, season).
type SportInfo struct {
	Key           string
	Label         string
	CurrentSeason string
	SeasonStart   time.Time
}

// Builder rebuilds the rollup files from scratch by listing all settled picks.
// Designed to run in the worker after each fetch+grade cycle.
type Builder struct {
	store     *storage.Store
	sportInfo map[string]SportInfo
	mu        sync.Mutex
}

// New returns a Builder.
func New(store *storage.Store, sports []SportInfo) *Builder {
	m := make(map[string]SportInfo, len(sports))
	for _, s := range sports {
		m[s.Key] = s
	}
	return &Builder{store: store, sportInfo: m}
}

// Rebuild regenerates summary + per-sport detail + today's daily history file.
// All three writes happen in the public bucket.
func (b *Builder) Rebuild(ctx context.Context, now time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	settled, err := b.loadAllSettled(ctx)
	if err != nil {
		return err
	}

	summary := models.AccuracySummary{
		GeneratedAt: now.UTC(),
		Version:     1,
		Totals:      computeWindowed(settled, now, nil),
		BySport:     map[string]models.SportRollup{},
	}
	bySport := groupBySport(settled)
	for sport, picks := range bySport {
		info := b.sportInfo[sport]
		seasonStart := info.SeasonStart
		windowed := computeWindowed(picks, now, &seasonStart)
		byMarket := computeByMarket(picks, now, seasonStart)
		summary.BySport[sport] = models.SportRollup{
			Label:         coalesce(info.Label, sport),
			CurrentSeason: info.CurrentSeason,
			SeasonStart:   formatDate(info.SeasonStart),
			Windows:       windowed,
			ByMarket:      byMarket,
		}
		// Per-sport detail
		detail := models.SportDetail{
			Sport:            sport,
			Label:            coalesce(info.Label, sport),
			CurrentSeason:    info.CurrentSeason,
			ByMarketByWindow: computeByMarketByWindow(picks, now, seasonStart),
			RecentPicks:      lastN(picks, 50),
		}
		if err := b.store.PutJSONPublic(ctx, storage.PathSportDetail(sport), detail); err != nil {
			return err
		}
	}
	if err := b.store.PutJSONPublic(ctx, storage.PathSummary(), summary); err != nil {
		return err
	}

	// Daily history snapshot for today.
	daily := buildDaily(settled, now)
	if err := b.store.PutJSONPublic(ctx, storage.PathDailyHistory(now), daily); err != nil {
		return err
	}
	return nil
}

// ----------------------------------------------------------------------
// loaders + math
// ----------------------------------------------------------------------

func (b *Builder) loadAllSettled(ctx context.Context) ([]models.SettledPick, error) {
	names, err := b.store.ListPrivate(ctx, "picks/")
	if err != nil {
		return nil, err
	}
	out := make([]models.SettledPick, 0, len(names))
	for _, name := range names {
		var sp models.SettledPick
		if err := b.store.GetJSONPrivate(ctx, name, &sp); err != nil {
			if errors.Is(err, storage.ErrNotFound) {
				continue
			}
			return nil, err
		}
		// We only roll up resolved picks (win/loss/push). Pending picks aren't
		// written to picks/ until the worker settles them.
		if sp.Result == models.ResultPending || sp.Result == "" {
			continue
		}
		out = append(out, sp)
	}
	// Stable sort newest-first by SettledAt (some queries care).
	sort.Slice(out, func(i, j int) bool {
		return out[i].SettledAt.After(out[j].SettledAt)
	})
	return out, nil
}

// computeWindowed returns stats keyed by "last_3d", "last_7d", "last_30d", "season", "all_time".
// Pass season=nil to skip the season window (used for the global Totals).
func computeWindowed(picks []models.SettledPick, now time.Time, season *time.Time) map[string]models.Stats {
	windows := map[string]time.Duration{
		"last_3d":  3 * 24 * time.Hour,
		"last_7d":  7 * 24 * time.Hour,
		"last_30d": 30 * 24 * time.Hour,
	}
	out := map[string]models.Stats{}
	for k, d := range windows {
		out[k] = tally(picks, now.Add(-d), now)
	}
	if season != nil && !season.IsZero() {
		out["season"] = tally(picks, *season, now)
	}
	out["all_time"] = tally(picks, time.Time{}, now)
	return out
}

func computeByMarket(picks []models.SettledPick, now time.Time, season time.Time) map[models.Market]models.MarketStats {
	out := map[models.Market]models.MarketStats{}
	for _, mkt := range []models.Market{models.MarketH2H, models.MarketSpreads, models.MarketTotals} {
		filtered := filterMarket(picks, mkt)
		out[mkt] = models.MarketStats{
			Last3d:  tally(filtered, now.Add(-3*24*time.Hour), now),
			Last7d:  tally(filtered, now.Add(-7*24*time.Hour), now),
			Last30d: tally(filtered, now.Add(-30*24*time.Hour), now),
			Season:  tally(filtered, season, now),
			AllTime: tally(filtered, time.Time{}, now),
		}
	}
	return out
}

func computeByMarketByWindow(picks []models.SettledPick, now time.Time, season time.Time) map[models.Market]map[string]models.Stats {
	out := map[models.Market]map[string]models.Stats{}
	for _, mkt := range []models.Market{models.MarketH2H, models.MarketSpreads, models.MarketTotals} {
		filtered := filterMarket(picks, mkt)
		w := map[string]models.Stats{
			"last_3d":  tally(filtered, now.Add(-3*24*time.Hour), now),
			"last_7d":  tally(filtered, now.Add(-7*24*time.Hour), now),
			"last_30d": tally(filtered, now.Add(-30*24*time.Hour), now),
			"all_time": tally(filtered, time.Time{}, now),
		}
		if !season.IsZero() {
			w["season"] = tally(filtered, season, now)
		}
		out[mkt] = w
	}
	return out
}

func tally(picks []models.SettledPick, since, until time.Time) models.Stats {
	var w, l, p int
	for _, sp := range picks {
		if !since.IsZero() && sp.SettledAt.Before(since) {
			continue
		}
		if !until.IsZero() && sp.SettledAt.After(until) {
			continue
		}
		switch sp.Result {
		case models.ResultWin:
			w++
		case models.ResultLoss:
			l++
		case models.ResultPush:
			p++
		}
	}
	pct := 0.0
	if w+l > 0 {
		pct = math.Round(float64(w)/float64(w+l)*1000) / 10 // one decimal
	}
	return models.Stats{W: w, L: l, P: p, Pct: pct, N: w + l + p}
}

func filterMarket(picks []models.SettledPick, m models.Market) []models.SettledPick {
	out := picks[:0]
	for _, sp := range picks {
		if sp.Market == m {
			out = append(out, sp)
		}
	}
	cp := make([]models.SettledPick, len(out))
	copy(cp, out)
	return cp
}

func groupBySport(picks []models.SettledPick) map[string][]models.SettledPick {
	out := map[string][]models.SettledPick{}
	for _, sp := range picks {
		out[sp.Sport] = append(out[sp.Sport], sp)
	}
	return out
}

func buildDaily(picks []models.SettledPick, now time.Time) any {
	day := now.UTC().Format("2006-01-02")
	dayStart, _ := time.Parse("2006-01-02", day)
	dayEnd := dayStart.Add(24 * time.Hour)

	type item struct {
		EventID    string         `json:"event_id"`
		Sport      string         `json:"sport"`
		Market     models.Market  `json:"market"`
		Selection  string         `json:"selection"`
		Confidence float64        `json:"confidence"`
		Result     models.Result  `json:"result"`
	}

	var items []item
	for _, sp := range picks {
		if sp.SettledAt.Before(dayStart) || !sp.SettledAt.Before(dayEnd) {
			continue
		}
		items = append(items, item{
			EventID:    sp.EventID,
			Sport:      sp.Sport,
			Market:     sp.Market,
			Selection:  sp.Selection,
			Confidence: sp.Confidence,
			Result:     sp.Result,
		})
	}
	return map[string]any{
		"date":  day,
		"stats": tally(picks, dayStart, dayEnd),
		"picks": items,
	}
}

func lastN(picks []models.SettledPick, n int) []models.SettledPick {
	if len(picks) <= n {
		return picks
	}
	return picks[:n]
}

func formatDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func coalesce(a, b string) string {
	if a == "" {
		return b
	}
	return a
}
