// Package odds is a thin client for the-odds-api.com v4. It surfaces only the
// endpoints we use in v1 (sports, odds, scores). Historical-odds is stubbed and
// only callable on the paid tier; on the free tier it returns ErrPaidOnly so
// the agent can fall back gracefully.
package odds

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/matthewbuxbaum/sports-project/internal/models"
)

const baseURL = "https://api.the-odds-api.com"

// ErrPaidOnly is returned when calling historical endpoints on the free tier.
var ErrPaidOnly = errors.New("odds: historical endpoints require paid plan")

// ErrRateLimited is returned on HTTP 429.
var ErrRateLimited = errors.New("odds: rate limited")

// Client wraps HTTP calls to The Odds API.
type Client struct {
	apiKey     string
	tier       string // "free" | "paid"
	httpClient *http.Client

	// Atomic snapshot of the most recent quota headers.
	requestsRemaining atomic.Int64
	requestsUsed      atomic.Int64
	lastCallCost      atomic.Int64
}

// New returns a configured Client.
func New(apiKey, tier string) *Client {
	t := tier
	if t != "paid" {
		t = "free"
	}
	return &Client{
		apiKey:     apiKey,
		tier:       t,
		httpClient: &http.Client{Timeout: 30 * time.Second},
	}
}

// Quota returns the most recent quota snapshot from response headers.
func (c *Client) Quota() (remaining, used, lastCost int64) {
	return c.requestsRemaining.Load(), c.requestsUsed.Load(), c.lastCallCost.Load()
}

// Tier reports "free" or "paid".
func (c *Client) Tier() string { return c.tier }

// Sport entry from /v4/sports.
type Sport struct {
	Key          string `json:"key"`
	Group        string `json:"group"`
	Title        string `json:"title"`
	Description  string `json:"description"`
	Active       bool   `json:"active"`
	HasOutrights bool   `json:"has_outrights"`
}

// ListSports returns active in-season sports. Free.
func (c *Client) ListSports(ctx context.Context) ([]Sport, error) {
	u := c.url("/v4/sports", nil)
	var out []Sport
	if err := c.do(ctx, u, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// OddsParams shapes a /v4/sports/{sport}/odds query.
type OddsParams struct {
	Sport   string
	Regions []string // e.g. ["us"]
	Markets []string // e.g. ["h2h","spreads","totals"]
}

// GetOdds fetches current odds for a sport. Returns one EventOdds per game.
func (c *Client) GetOdds(ctx context.Context, p OddsParams) ([]models.EventOdds, error) {
	if p.Sport == "" {
		return nil, errors.New("odds: sport is required")
	}
	q := url.Values{}
	q.Set("regions", strings.Join(p.Regions, ","))
	q.Set("markets", strings.Join(p.Markets, ","))
	q.Set("oddsFormat", "american")
	q.Set("dateFormat", "iso")
	u := c.url(fmt.Sprintf("/v4/sports/%s/odds", url.PathEscape(p.Sport)), q)

	var raw []rawOddsEvent
	if err := c.do(ctx, u, &raw); err != nil {
		return nil, err
	}
	out := make([]models.EventOdds, 0, len(raw))
	for _, r := range raw {
		out = append(out, r.toModel())
	}
	return out, nil
}

// GetScores returns live + recently-completed games for a sport.
// daysFrom must be 1..3 (or 0 to omit, returning only live + upcoming).
func (c *Client) GetScores(ctx context.Context, sport string, daysFrom int) ([]models.GameScore, error) {
	q := url.Values{}
	if daysFrom > 0 {
		if daysFrom > 3 {
			daysFrom = 3
		}
		q.Set("daysFrom", strconv.Itoa(daysFrom))
	}
	q.Set("dateFormat", "iso")
	u := c.url(fmt.Sprintf("/v4/sports/%s/scores", url.PathEscape(sport)), q)

	var raw []rawScore
	if err := c.do(ctx, u, &raw); err != nil {
		return nil, err
	}
	out := make([]models.GameScore, 0, len(raw))
	for _, r := range raw {
		out = append(out, r.toModel(sport))
	}
	return out, nil
}

// GetHistoricalOdds is stubbed to return ErrPaidOnly on the free tier.
// On paid tiers we'd implement /v4/historical/sports/{sport}/odds?date=...
func (c *Client) GetHistoricalOdds(ctx context.Context, sport string, at time.Time, p OddsParams) ([]models.EventOdds, error) {
	if c.tier != "paid" {
		return nil, ErrPaidOnly
	}
	q := url.Values{}
	q.Set("regions", strings.Join(p.Regions, ","))
	q.Set("markets", strings.Join(p.Markets, ","))
	q.Set("oddsFormat", "american")
	q.Set("dateFormat", "iso")
	q.Set("date", at.UTC().Format(time.RFC3339))
	u := c.url(fmt.Sprintf("/v4/historical/sports/%s/odds", url.PathEscape(sport)), q)

	var wrap struct {
		Timestamp string         `json:"timestamp"`
		Data      []rawOddsEvent `json:"data"`
	}
	if err := c.do(ctx, u, &wrap); err != nil {
		return nil, err
	}
	out := make([]models.EventOdds, 0, len(wrap.Data))
	for _, r := range wrap.Data {
		out = append(out, r.toModel())
	}
	return out, nil
}

// ----------------------------------------------------------------------
// internal HTTP plumbing
// ----------------------------------------------------------------------

func (c *Client) url(path string, q url.Values) string {
	if q == nil {
		q = url.Values{}
	}
	q.Set("apiKey", c.apiKey)
	return baseURL + path + "?" + q.Encode()
}

func (c *Client) do(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if v := resp.Header.Get("x-requests-remaining"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			c.requestsRemaining.Store(n)
		}
	}
	if v := resp.Header.Get("x-requests-used"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			c.requestsUsed.Store(n)
		}
	}
	if v := resp.Header.Get("x-requests-last"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			c.lastCallCost.Store(n)
		}
	}

	if resp.StatusCode == http.StatusTooManyRequests {
		return ErrRateLimited
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("odds: http %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// ----------------------------------------------------------------------
// raw response shapes (private; converted to models)
// ----------------------------------------------------------------------

type rawOddsEvent struct {
	ID           string    `json:"id"`
	SportKey     string    `json:"sport_key"`
	SportTitle   string    `json:"sport_title"`
	CommenceTime time.Time `json:"commence_time"`
	HomeTeam     string    `json:"home_team"`
	AwayTeam     string    `json:"away_team"`
	Bookmakers   []struct {
		Key        string    `json:"key"`
		Title      string    `json:"title"`
		LastUpdate time.Time `json:"last_update"`
		Markets    []struct {
			Key        string    `json:"key"`
			LastUpdate time.Time `json:"last_update"`
			Outcomes   []struct {
				Name        string  `json:"name"`
				Description string  `json:"description"`
				Price       float64 `json:"price"`
				Point       float64 `json:"point"`
			} `json:"outcomes"`
		} `json:"markets"`
	} `json:"bookmakers"`
}

func (r rawOddsEvent) toModel() models.EventOdds {
	out := models.EventOdds{
		Event: models.Event{
			ID:           r.ID,
			Sport:        r.SportKey,
			SportTitle:   r.SportTitle,
			HomeTeam:     r.HomeTeam,
			AwayTeam:     r.AwayTeam,
			CommenceTime: r.CommenceTime,
		},
	}
	for _, b := range r.Bookmakers {
		bm := models.Bookmaker{Key: b.Key, Title: b.Title, LastUpdate: b.LastUpdate}
		for _, m := range b.Markets {
			ml := models.MarketLine{Key: models.Market(m.Key), LastUpdate: m.LastUpdate}
			for _, o := range m.Outcomes {
				ml.Outcomes = append(ml.Outcomes, models.Outcome{
					Name:        o.Name,
					Description: o.Description,
					Price:       o.Price,
					Point:       o.Point,
				})
			}
			bm.Markets = append(bm.Markets, ml)
		}
		out.Bookmakers = append(out.Bookmakers, bm)
	}
	return out
}

type rawScore struct {
	ID           string    `json:"id"`
	SportTitle   string    `json:"sport_title"`
	CommenceTime time.Time `json:"commence_time"`
	Completed    bool      `json:"completed"`
	HomeTeam     string    `json:"home_team"`
	AwayTeam     string    `json:"away_team"`
	Scores       []struct {
		Name  string `json:"name"`
		Score string `json:"score"`
	} `json:"scores"`
	LastUpdate string `json:"last_update"`
}

func (r rawScore) toModel(sport string) models.GameScore {
	out := models.GameScore{
		EventID:   r.ID,
		Sport:     sport,
		HomeTeam:  r.HomeTeam,
		AwayTeam:  r.AwayTeam,
		Completed: r.Completed,
		StartTime: r.CommenceTime,
	}
	for _, s := range r.Scores {
		n, _ := strconv.Atoi(s.Score)
		switch s.Name {
		case r.HomeTeam:
			out.HomeScore = n
		case r.AwayTeam:
			out.AwayScore = n
		}
	}
	if t, err := time.Parse(time.RFC3339, r.LastUpdate); err == nil {
		out.EndTime = t
	}
	return out
}
