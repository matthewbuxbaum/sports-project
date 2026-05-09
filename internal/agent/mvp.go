package agent

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"text/template"
	"time"

	"github.com/matthewbuxbaum/sports-project/internal/models"
	"github.com/matthewbuxbaum/sports-project/internal/results"
	"github.com/matthewbuxbaum/sports-project/internal/storage"
)

//go:embed system.embed.md
var systemPromptTmpl string

//go:embed analysis.embed.md
var analysisPromptTmpl string

const promptVersion = "v1.0"

// MVPAgent wraps Agent with the domain knowledge required to analyze a single
// sports betting event end-to-end.
type MVPAgent struct {
	agent     *Agent
	store     *storage.Store
	results   results.Provider

	systemPrompt string
	analysisTmpl *template.Template
}

// NewMVPAgent assembles the application-level agent.
func NewMVPAgent(a *Agent, store *storage.Store, rp results.Provider) (*MVPAgent, error) {
	tmpl, err := template.New("analysis").Parse(analysisPromptTmpl)
	if err != nil {
		return nil, err
	}
	return &MVPAgent{
		agent:        a,
		store:        store,
		results:      rp,
		systemPrompt: systemPromptTmpl,
		analysisTmpl: tmpl,
	}, nil
}

// AnalysisOutput is the JSON the model must produce.
type AnalysisOutput struct {
	Picks []struct {
		Market     string  `json:"market"`
		Selection  string  `json:"selection"`
		Point      float64 `json:"point"`
		Book       string  `json:"book"`
		Price      float64 `json:"price"`
		Confidence float64 `json:"confidence"`
		Reason     string  `json:"reason"`
	} `json:"picks"`
	Teaser       string   `json:"teaser"`
	FullAnalysis string   `json:"full_analysis"`
	KeyFactors   []string `json:"key_factors"`
}

// Analyze runs MVP on a single event and returns a fully-populated Analysis.
func (m *MVPAgent) Analyze(ctx context.Context, ev models.EventOdds, label string) (*models.Analysis, error) {
	prompt, err := m.renderUserPrompt(ev, label)
	if err != nil {
		return nil, err
	}

	tools := m.buildTools(ev)

	out, err := m.agent.Run(ctx, RunRequest{
		System: m.systemPrompt,
		User:   prompt,
		Tools:  tools,
	})
	if err != nil {
		return nil, fmt.Errorf("agent run: %w", err)
	}

	var parsed AnalysisOutput
	if err := json.Unmarshal([]byte(extractJSON(out)), &parsed); err != nil {
		return nil, fmt.Errorf("parse agent output: %w (raw: %.300s)", err, out)
	}

	a := &models.Analysis{
		EventID:       ev.ID,
		Sport:         ev.Sport,
		GeneratedAt:   time.Now().UTC(),
		Model:         m.agent.model,
		PromptVersion: promptVersion,
		Teaser:        parsed.Teaser,
		FullAnalysis:  parsed.FullAnalysis,
		KeyFactors:    parsed.KeyFactors,
	}
	for _, p := range parsed.Picks {
		mkt := models.Market(strings.ToLower(strings.TrimSpace(p.Market)))
		if mkt != models.MarketH2H && mkt != models.MarketSpreads && mkt != models.MarketTotals {
			continue
		}
		a.Picks = append(a.Picks, models.ScoredPick{
			Pick: models.Pick{
				Market:    mkt,
				Selection: p.Selection,
				Point:     p.Point,
				Book:      p.Book,
				Price:     p.Price,
			},
			Confidence: clamp01(p.Confidence),
			Reason:     truncate(p.Reason, 240),
		})
	}
	return a, nil
}

func (m *MVPAgent) renderUserPrompt(ev models.EventOdds, label string) (string, error) {
	data := struct {
		SportKey, SportLabel, AwayTeam, HomeTeam, CommenceTime string
		OddsBlock                                              string
	}{
		SportKey:     ev.Sport,
		SportLabel:   label,
		AwayTeam:     ev.AwayTeam,
		HomeTeam:     ev.HomeTeam,
		CommenceTime: ev.CommenceTime.UTC().Format(time.RFC3339),
		OddsBlock:    formatOddsBlock(ev),
	}
	var buf strings.Builder
	if err := m.analysisTmpl.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// formatOddsBlock renders bookmakers/markets/outcomes as a compact, deterministic
// markdown block.
func formatOddsBlock(ev models.EventOdds) string {
	var sb strings.Builder
	for _, b := range ev.Bookmakers {
		fmt.Fprintf(&sb, "## %s (%s)\n", b.Title, b.Key)
		for _, mk := range b.Markets {
			fmt.Fprintf(&sb, "- **%s**:", mk.Key)
			for _, o := range mk.Outcomes {
				if o.Point != 0 {
					fmt.Fprintf(&sb, " %s %+g @ %g;", o.Name, o.Point, o.Price)
				} else {
					fmt.Fprintf(&sb, " %s @ %g;", o.Name, o.Price)
				}
			}
			sb.WriteString("\n")
		}
	}
	return sb.String()
}

// ----------------------------------------------------------------------
// Tools
// ----------------------------------------------------------------------

// buildTools returns the toolset MVP can call. Each tool reads from our own GCS
// (line-movement snapshots) or ESPN (recent outcomes), avoiding any free-tier
// Odds-API historical-odds quota.
func (m *MVPAgent) buildTools(ev models.EventOdds) []Tool {
	return []Tool{
		{
			Name:        "get_line_movement",
			Description: "Return our internal odds snapshots for this sport over the last N hours, so you can see how the line has moved.",
			Schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"hours": map[string]any{"type": "integer", "minimum": 1, "maximum": 168, "default": 48},
				},
				"required": []string{},
			},
			Run: func(ctx context.Context, args json.RawMessage) (any, error) {
				var in struct {
					Hours int `json:"hours"`
				}
				_ = json.Unmarshal(args, &in)
				if in.Hours <= 0 {
					in.Hours = 48
				}
				return m.toolLineMovement(ctx, ev, in.Hours)
			},
		},
		{
			Name:        "get_recent_results",
			Description: "Return the last N completed games for either team in this matchup, sourced from ESPN's free public scoreboard.",
			Schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"days": map[string]any{"type": "integer", "minimum": 1, "maximum": 60, "default": 21},
				},
				"required": []string{},
			},
			Run: func(ctx context.Context, args json.RawMessage) (any, error) {
				var in struct {
					Days int `json:"days"`
				}
				_ = json.Unmarshal(args, &in)
				if in.Days <= 0 {
					in.Days = 21
				}
				return m.toolRecentResults(ctx, ev, in.Days)
			},
		},
		{
			Name:        "get_h2h_history",
			Description: "Return prior meetings between the two teams in this matchup over the last 2 seasons, sourced from ESPN.",
			Schema: map[string]any{
				"type": "object",
				"properties": map[string]any{},
				"required":   []string{},
			},
			Run: func(ctx context.Context, args json.RawMessage) (any, error) {
				return m.toolH2H(ctx, ev)
			},
		},
	}
}

func (m *MVPAgent) toolLineMovement(ctx context.Context, ev models.EventOdds, hours int) (any, error) {
	now := time.Now().UTC()
	since := now.Add(-time.Duration(hours) * time.Hour)

	type snap struct {
		Time    string  `json:"time"`
		Book    string  `json:"book"`
		Market  string  `json:"market"`
		Outcome string  `json:"outcome"`
		Point   float64 `json:"point,omitempty"`
		Price   float64 `json:"price"`
	}
	var out []snap

	day := since.Truncate(24 * time.Hour)
	for !day.After(now) {
		prefix := fmt.Sprintf("odds/%s/%s/", ev.Sport, day.Format("2006-01-02"))
		objs, err := m.store.ListPrivate(ctx, prefix)
		if err != nil {
			return nil, err
		}
		for _, name := range objs {
			var snapEvents []models.EventOdds
			if err := m.store.GetJSONPrivate(ctx, name, &snapEvents); err != nil {
				continue
			}
			for _, e := range snapEvents {
				if e.ID != ev.ID {
					continue
				}
				for _, b := range e.Bookmakers {
					for _, mk := range b.Markets {
						for _, o := range mk.Outcomes {
							out = append(out, snap{
								Time:    b.LastUpdate.UTC().Format(time.RFC3339),
								Book:    b.Key,
								Market:  string(mk.Key),
								Outcome: o.Name,
								Point:   o.Point,
								Price:   o.Price,
							})
						}
					}
				}
			}
		}
		day = day.Add(24 * time.Hour)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time < out[j].Time })
	return map[string]any{"snapshots": out, "count": len(out)}, nil
}

func (m *MVPAgent) toolRecentResults(ctx context.Context, ev models.EventOdds, days int) (any, error) {
	now := time.Now().UTC()
	type result struct {
		Date     string `json:"date"`
		Home     string `json:"home"`
		Away     string `json:"away"`
		HomeScore int   `json:"home_score"`
		AwayScore int   `json:"away_score"`
	}
	var out []result
	for i := 0; i < days; i++ {
		d := now.Add(-time.Duration(i+1) * 24 * time.Hour)
		games, err := m.results.Day(ctx, ev.Sport, d)
		if err != nil {
			continue
		}
		for _, g := range games {
			if !involvesEither(g, ev) {
				continue
			}
			out = append(out, result{
				Date:      g.StartTime.UTC().Format("2006-01-02"),
				Home:      g.HomeTeam,
				Away:      g.AwayTeam,
				HomeScore: g.HomeScore,
				AwayScore: g.AwayScore,
			})
		}
	}
	return map[string]any{"results": out, "count": len(out)}, nil
}

func (m *MVPAgent) toolH2H(ctx context.Context, ev models.EventOdds) (any, error) {
	// Cap at 120 days so we don't blow the model's tool budget. NFL teams play
	// 1-2 times/year; basketball/baseball play within ~120 days.
	now := time.Now().UTC()
	type result struct {
		Date     string `json:"date"`
		Home     string `json:"home"`
		Away     string `json:"away"`
		HomeScore int   `json:"home_score"`
		AwayScore int   `json:"away_score"`
	}
	var out []result
	for i := 0; i < 120; i++ {
		select {
		case <-ctx.Done():
			return map[string]any{"meetings": out, "count": len(out), "truncated": true}, nil
		default:
		}
		d := now.Add(-time.Duration(i+1) * 24 * time.Hour)
		games, err := m.results.Day(ctx, ev.Sport, d)
		if err != nil {
			continue
		}
		for _, g := range games {
			if !isH2H(g, ev) {
				continue
			}
			out = append(out, result{
				Date:      g.StartTime.UTC().Format("2006-01-02"),
				Home:      g.HomeTeam,
				Away:      g.AwayTeam,
				HomeScore: g.HomeScore,
				AwayScore: g.AwayScore,
			})
		}
		if len(out) >= 6 {
			break
		}
	}
	return map[string]any{"meetings": out, "count": len(out)}, nil
}

func involvesEither(g models.GameScore, ev models.EventOdds) bool {
	teams := []string{g.HomeTeam, g.AwayTeam}
	for _, t := range teams {
		if equalsTeam(t, ev.HomeTeam) || equalsTeam(t, ev.AwayTeam) {
			return true
		}
	}
	return false
}

func isH2H(g models.GameScore, ev models.EventOdds) bool {
	a := equalsTeam(g.HomeTeam, ev.HomeTeam) && equalsTeam(g.AwayTeam, ev.AwayTeam)
	b := equalsTeam(g.HomeTeam, ev.AwayTeam) && equalsTeam(g.AwayTeam, ev.HomeTeam)
	return a || b
}

// equalsTeam normalizes whitespace + case + prefixes for fuzzy matching between
// Odds API and ESPN team names ("LA Rams" vs "Los Angeles Rams").
func equalsTeam(a, b string) bool {
	na := normalizeTeam(a)
	nb := normalizeTeam(b)
	if na == nb {
		return true
	}
	return strings.HasSuffix(na, nb) || strings.HasSuffix(nb, na)
}

func normalizeTeam(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, ".", "")
	s = strings.Join(strings.Fields(s), " ")
	return s
}

// extractJSON pulls a JSON object out of an LLM string in case the model
// accidentally added prose.
func extractJSON(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, "{"); i > 0 {
		s = s[i:]
	}
	if j := strings.LastIndex(s, "}"); j >= 0 && j < len(s)-1 {
		s = s[:j+1]
	}
	return s
}

func clamp01(f float64) float64 {
	if f < 0 {
		return 0
	}
	if f > 1 {
		return 1
	}
	return f
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "..."
}
