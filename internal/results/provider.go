// Package results provides historical game outcomes. The Odds API only exposes
// the last 3 days of scores, so for past-season analysis we use ESPN's free,
// undocumented-but-stable public scoreboard API. Wrapped behind an interface so
// we can swap to SportsDataIO / API-Sports / TheSportsDB later.
package results

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/matthewbuxbaum/sports-project/internal/models"
)

// Provider returns finished game scores for a date range.
type Provider interface {
	// Day fetches all completed games on the given UTC date for a sport.
	// `sport` is the project-canonical key (e.g. "americanfootball_nfl").
	Day(ctx context.Context, sport string, day time.Time) ([]models.GameScore, error)
}

// ESPN implements Provider against site.api.espn.com.
type ESPN struct {
	httpClient *http.Client
	mapping    map[string]espnPath // canonical sport key -> ESPN sport/league
}

type espnPath struct {
	sport, league string
}

// NewESPN returns an ESPN-backed Provider configured for the major US leagues.
func NewESPN() *ESPN {
	return &ESPN{
		httpClient: &http.Client{Timeout: 20 * time.Second},
		mapping: map[string]espnPath{
			"americanfootball_nfl":   {"football", "nfl"},
			"americanfootball_ncaaf": {"football", "college-football"},
			"basketball_nba":         {"basketball", "nba"},
			"basketball_ncaab":       {"basketball", "mens-college-basketball"},
			"baseball_mlb":           {"baseball", "mlb"},
			"icehockey_nhl":          {"hockey", "nhl"},
			"soccer_usa_mls":         {"soccer", "usa.1"},
		},
	}
}

// Day implements Provider.
func (e *ESPN) Day(ctx context.Context, sport string, day time.Time) ([]models.GameScore, error) {
	p, ok := e.mapping[sport]
	if !ok {
		return nil, fmt.Errorf("results: no ESPN mapping for sport %q", sport)
	}
	dateStr := day.UTC().Format("20060102")
	u := fmt.Sprintf(
		"https://site.api.espn.com/apis/site/v2/sports/%s/%s/scoreboard?dates=%s",
		p.sport, p.league, dateStr,
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := e.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("espn fetch: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("espn http %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var raw espnScoreboard
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("espn decode: %w", err)
	}

	out := make([]models.GameScore, 0, len(raw.Events))
	for _, ev := range raw.Events {
		gs, ok := ev.toModel(sport)
		if !ok {
			continue
		}
		out = append(out, gs)
	}
	return out, nil
}

// ----------------------------------------------------------------------
// raw ESPN shapes
// ----------------------------------------------------------------------

type espnScoreboard struct {
	Events []espnEvent `json:"events"`
}

type espnEvent struct {
	ID            string `json:"id"`
	Date          string `json:"date"`
	Name          string `json:"name"`
	ShortName     string `json:"shortName"`
	Status        struct {
		Type struct {
			Completed bool   `json:"completed"`
			State     string `json:"state"` // "post" when finished
			Detail    string `json:"detail"`
		} `json:"type"`
	} `json:"status"`
	Competitions []struct {
		Competitors []struct {
			HomeAway string `json:"homeAway"`
			Score    string `json:"score"`
			Team     struct {
				DisplayName string `json:"displayName"`
				Name        string `json:"name"`
			} `json:"team"`
		} `json:"competitors"`
	} `json:"competitions"`
}

func (e espnEvent) toModel(sport string) (models.GameScore, bool) {
	if !e.Status.Type.Completed {
		return models.GameScore{}, false
	}
	if len(e.Competitions) == 0 {
		return models.GameScore{}, false
	}
	gs := models.GameScore{EventID: e.ID, Sport: sport, Completed: true}
	if t, err := time.Parse(time.RFC3339, e.Date); err == nil {
		gs.StartTime = t
	}
	for _, c := range e.Competitions[0].Competitors {
		score, _ := strconv.Atoi(c.Score)
		switch c.HomeAway {
		case "home":
			gs.HomeTeam = c.Team.DisplayName
			gs.HomeScore = score
		case "away":
			gs.AwayTeam = c.Team.DisplayName
			gs.AwayScore = score
		}
	}
	if gs.HomeTeam == "" || gs.AwayTeam == "" {
		return models.GameScore{}, false
	}
	return gs, true
}
