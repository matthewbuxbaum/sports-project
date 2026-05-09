// Package models defines the shared types used across the API server, worker,
// agent, and storage layer. JSON tags align with the documented GCS object layouts.
package models

import "time"

// Market is a betting market type.
type Market string

const (
	MarketH2H     Market = "h2h"     // moneyline
	MarketSpreads Market = "spreads" // point spread
	MarketTotals  Market = "totals"  // over/under
)

// Result is the outcome of a settled pick.
type Result string

const (
	ResultPending Result = "pending"
	ResultWin     Result = "win"
	ResultLoss    Result = "loss"
	ResultPush    Result = "push"
)

// Tier is the access level a token grants.
type Tier string

const (
	TierFree Tier = "free"
	TierDay  Tier = "day"
	TierSub  Tier = "sub"
)

// ----------------------------------------------------------------------
// Odds + events
// ----------------------------------------------------------------------

// Event mirrors a game/match.
type Event struct {
	ID           string    `json:"id"`
	Sport        string    `json:"sport"`
	SportTitle   string    `json:"sport_title,omitempty"`
	HomeTeam     string    `json:"home_team"`
	AwayTeam     string    `json:"away_team"`
	CommenceTime time.Time `json:"commence_time"`
}

// Outcome inside a market (e.g. one side of an h2h, one team of a spread, Over/Under).
type Outcome struct {
	Name        string  `json:"name"`              // team name OR "Over"/"Under"
	Description string  `json:"description,omitempty"`
	Price       float64 `json:"price"`             // American odds (negative or positive int as float)
	Point       float64 `json:"point,omitempty"`   // spread points or total
}

// MarketLine is one bookmaker's market for an event.
type MarketLine struct {
	Key        Market    `json:"key"`
	LastUpdate time.Time `json:"last_update,omitempty"`
	Outcomes   []Outcome `json:"outcomes"`
}

// Bookmaker entry.
type Bookmaker struct {
	Key        string       `json:"key"`
	Title      string       `json:"title"`
	LastUpdate time.Time    `json:"last_update,omitempty"`
	Markets    []MarketLine `json:"markets"`
}

// EventOdds bundles an event with its bookmakers' lines.
type EventOdds struct {
	Event
	Bookmakers []Bookmaker `json:"bookmakers"`
}

// GameScore is the final result of an event.
type GameScore struct {
	EventID   string    `json:"event_id"`
	Sport     string    `json:"sport"`
	HomeTeam  string    `json:"home_team"`
	AwayTeam  string    `json:"away_team"`
	HomeScore int       `json:"home_score"`
	AwayScore int       `json:"away_score"`
	Completed bool      `json:"completed"`
	StartTime time.Time `json:"start_time"`
	EndTime   time.Time `json:"end_time,omitempty"`
}

// Winner returns the name of the winning team or "" on tie/incomplete.
func (g GameScore) Winner() string {
	if !g.Completed {
		return ""
	}
	switch {
	case g.HomeScore > g.AwayScore:
		return g.HomeTeam
	case g.AwayScore > g.HomeScore:
		return g.AwayTeam
	default:
		return ""
	}
}

// ----------------------------------------------------------------------
// Analyses + picks
// ----------------------------------------------------------------------

// Pick is a single MVP recommendation in a market.
type Pick struct {
	Market    Market  `json:"market"`
	Selection string  `json:"selection"`         // team name or "Over"/"Under"
	Point     float64 `json:"point,omitempty"`   // for spreads/totals
	Book      string  `json:"book"`              // recommended bookmaker key
	Price     float64 `json:"price"`             // American odds at recommendation time
}

// Analysis is the full agent output for a single event.
type Analysis struct {
	EventID       string    `json:"event_id"`
	Sport         string    `json:"sport"`
	GeneratedAt   time.Time `json:"generated_at"`
	Model         string    `json:"model"`
	PromptVersion string    `json:"prompt_version"`

	Picks         []ScoredPick `json:"picks"`           // typically up to 3 (h2h, spreads, totals)
	PickOfDay     bool         `json:"pick_of_day"`
	Teaser        string       `json:"teaser"`          // <=200 chars, free-tier preview
	FullAnalysis  string       `json:"full_analysis"`   // markdown, paid only
	KeyFactors    []string     `json:"key_factors"`     // bullets, paid only
}

// ScoredPick attaches confidence + reasoning to a Pick.
type ScoredPick struct {
	Pick
	Confidence float64 `json:"confidence"` // 0..1
	Reason     string  `json:"reason,omitempty"`
}

// SettledPick is the immutable record written to picks/{event_id}_{market}.json
// once the event finishes. Source of truth for accuracy rollups.
type SettledPick struct {
	EventID    string    `json:"event_id"`
	Sport      string    `json:"sport"`
	Market     Market    `json:"market"`
	Selection  string    `json:"selection"`
	Point      float64   `json:"point,omitempty"`
	Confidence float64   `json:"confidence"`
	Result     Result    `json:"result"`
	HomeScore  int       `json:"home_score"`
	AwayScore  int       `json:"away_score"`
	SettledAt  time.Time `json:"settled_at"`
}

// PickOfDayPointer indexes the chosen analysis for a sport on a given UTC date.
type PickOfDayPointer struct {
	Sport     string    `json:"sport"`
	Date      string    `json:"date"`      // YYYY-MM-DD (UTC)
	EventID   string    `json:"event_id"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ----------------------------------------------------------------------
// Accuracy rollups (public bucket)
// ----------------------------------------------------------------------

// Stats is W/L/P counts + percentage and total settled.
type Stats struct {
	W   int     `json:"w"`
	L   int     `json:"l"`
	P   int     `json:"p"`
	Pct float64 `json:"pct"` // wins / (w+l), pushes excluded; rounded to 0.1
	N   int     `json:"n"`   // total settled = w+l+p
}

// SportRollup is one sport's accuracy rollup.
type SportRollup struct {
	Label         string                 `json:"label"`
	CurrentSeason string                 `json:"current_season,omitempty"`
	SeasonStart   string                 `json:"season_start,omitempty"`
	Windows       map[string]Stats       `json:"windows"`        // last_3d, last_7d, last_30d, season, all_time
	ByMarket      map[Market]MarketStats `json:"by_market"`
}

// MarketStats holds per-market stats keyed by window.
type MarketStats struct {
	Season   Stats `json:"season,omitempty"`
	Last3d   Stats `json:"last_3d,omitempty"`
	Last7d   Stats `json:"last_7d,omitempty"`
	Last30d  Stats `json:"last_30d,omitempty"`
	AllTime  Stats `json:"all_time,omitempty"`
}

// AccuracySummary is the home-dashboard fetch (one HTTP call).
type AccuracySummary struct {
	GeneratedAt time.Time              `json:"generated_at"`
	Version     int                    `json:"version"`
	Totals      map[string]Stats       `json:"totals"` // last_3d, last_7d, last_30d, all_time
	BySport     map[string]SportRollup `json:"by_sport"`
}

// SportDetail is the per-sport drilldown (lazy-loaded on tap).
type SportDetail struct {
	Sport            string                       `json:"sport"`
	Label            string                       `json:"label"`
	CurrentSeason    string                       `json:"current_season,omitempty"`
	ByMarketByWindow map[Market]map[string]Stats `json:"by_market_x_window"`
	RecentPicks      []SettledPick                `json:"recent_picks"`
}

// ----------------------------------------------------------------------
// Auth + payments
// ----------------------------------------------------------------------

// Token is the GCS-backed session record at tokens/{date}/{rand}.json.
type Token struct {
	SessionID      string    `json:"session_id"`              // Stripe checkout session
	CustomerID     string    `json:"customer_id,omitempty"`   // Stripe customer (sub only)
	SubscriptionID string    `json:"subscription_id,omitempty"`
	IssuedAt       time.Time `json:"issued_at"`
	ExpiresAt      time.Time `json:"expires_at"`
	Valid          bool      `json:"valid"`
	Tier           Tier      `json:"tier"`   // "day" or "sub"
	Scope          []string  `json:"scope"`  // ["odds"] in v1; ["odds","fantasy"] in v2
	V              int       `json:"v"`      // schema version
}

// Customer is the GCS-backed subscriber record at customers/{customer_id}.json.
type Customer struct {
	CustomerID         string    `json:"customer_id"`
	Email              string    `json:"email"`
	SubscriptionID     string    `json:"subscription_id"`
	Status             string    `json:"status"` // active | past_due | canceled
	CurrentPeriodEnd   time.Time `json:"current_period_end"`
	CurrentTokenPath   string    `json:"current_token_path"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

// Payment is the audit record at payments/{stripe_session_id}.json.
type Payment struct {
	SessionID      string    `json:"session_id"`
	Mode           string    `json:"mode"` // "payment" | "subscription"
	CustomerID     string    `json:"customer_id,omitempty"`
	SubscriptionID string    `json:"subscription_id,omitempty"`
	AmountCents    int       `json:"amount_cents"`
	Currency       string    `json:"currency"`
	Email          string    `json:"email,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	Status         string    `json:"status"` // "paid" | "refunded" | "disputed"
}
