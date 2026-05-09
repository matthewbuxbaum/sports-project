// Package pickofday selects the highest-confidence pick for each sport on each
// UTC day. The result is published to gs://private/pick-of-day/{date}/{sport}.json
// and surfaced to all users (free + paid) via /api/pick-of-day.
package pickofday

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/matthewbuxbaum/sports-project/internal/models"
	"github.com/matthewbuxbaum/sports-project/internal/storage"
)

// Selector picks the daily highlight per sport.
type Selector struct {
	store *storage.Store
}

// New constructs a Selector.
func New(s *storage.Store) *Selector { return &Selector{store: s} }

// Run selects + writes today's pick-of-day for each sport with at least one
// analysis. Returns the chosen event IDs keyed by sport.
func (s *Selector) Run(ctx context.Context, now time.Time, sports []string) (map[string]string, error) {
	chosen := map[string]string{}
	for _, sport := range sports {
		analyses, err := s.candidatesForSport(ctx, sport, now)
		if err != nil {
			return nil, err
		}
		best := pickHighest(analyses)
		if best == nil {
			continue
		}
		// Mark + write pick-of-day pointer.
		ptr := models.PickOfDayPointer{
			Sport:     sport,
			Date:      now.UTC().Format("2006-01-02"),
			EventID:   best.EventID,
			UpdatedAt: now.UTC(),
		}
		if err := s.store.PutJSONPrivate(ctx, storage.PathPickOfDay(sport, now), ptr); err != nil {
			return nil, err
		}
		// Stamp the analysis itself with PickOfDay=true.
		best.PickOfDay = true
		if err := s.store.PutJSONPrivate(ctx, storage.PathAnalysis(best.EventID), best); err != nil {
			return nil, err
		}
		chosen[sport] = best.EventID
	}
	return chosen, nil
}

// Lookup returns the chosen analysis for a sport on the given UTC day.
// Returns ErrNotFound if none chosen yet.
func (s *Selector) Lookup(ctx context.Context, sport string, day time.Time) (*models.Analysis, error) {
	var ptr models.PickOfDayPointer
	if err := s.store.GetJSONPrivate(ctx, storage.PathPickOfDay(sport, day), &ptr); err != nil {
		return nil, err
	}
	var a models.Analysis
	if err := s.store.GetJSONPrivate(ctx, storage.PathAnalysis(ptr.EventID), &a); err != nil {
		return nil, err
	}
	return &a, nil
}

// candidatesForSport reads today's analyses for a sport. We pick from analyses
// generated within the last 24h that point at events with kickoff in the next
// 36h (so we don't promote stale picks).
func (s *Selector) candidatesForSport(ctx context.Context, sport string, now time.Time) ([]*models.Analysis, error) {
	names, err := s.store.ListPrivate(ctx, "analyses/odds/")
	if err != nil {
		return nil, err
	}
	var out []*models.Analysis
	cutoff := now.Add(-24 * time.Hour)
	for _, name := range names {
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		var a models.Analysis
		if err := s.store.GetJSONPrivate(ctx, name, &a); err != nil {
			if errors.Is(err, storage.ErrNotFound) {
				continue
			}
			return nil, err
		}
		if a.Sport != sport {
			continue
		}
		if a.GeneratedAt.Before(cutoff) {
			continue
		}
		// Need at least one pick to be eligible.
		if len(a.Picks) == 0 {
			continue
		}
		// We don't have the event commence time on the analysis; we trust the
		// worker to only run analyses on upcoming events. If we wanted to be
		// strict, we'd join against odds; skipping for v1.
		out = append(out, &a)
	}
	return out, nil
}

// pickHighest picks the analysis whose top pick has the highest confidence.
// Stable: ties broken by event id alphabetically for reproducibility.
func pickHighest(analyses []*models.Analysis) *models.Analysis {
	if len(analyses) == 0 {
		return nil
	}
	type scored struct {
		a    *models.Analysis
		conf float64
	}
	all := make([]scored, 0, len(analyses))
	for _, a := range analyses {
		top := 0.0
		for _, p := range a.Picks {
			if p.Confidence > top {
				top = p.Confidence
			}
		}
		all = append(all, scored{a, top})
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].conf != all[j].conf {
			return all[i].conf > all[j].conf
		}
		return all[i].a.EventID < all[j].a.EventID
	})
	if all[0].conf == 0 {
		return nil
	}
	return all[0].a
}
