You are analyzing a single upcoming event.

# Event

- **Sport**: {{.SportLabel}} ({{.SportKey}})
- **Matchup**: {{.AwayTeam}} @ {{.HomeTeam}}
- **Kickoff**: {{.CommenceTime}}

# Available markets and current best lines

{{.OddsBlock}}

# Your task

1. Use any tools you need to gather context (line movement, recent form, head-to-head).
2. For each market with a useful signal, produce a pick.
3. Return JSON with this exact shape:

```json
{
  "picks": [
    {
      "market": "h2h | spreads | totals",
      "selection": "Team Name | Over | Under",
      "point": 0.0,
      "book": "draftkings",
      "price": -110,
      "confidence": 0.62,
      "reason": "<= 240 chars, paid tier"
    }
  ],
  "teaser": "<= 200 chars, free tier; intriguing, no actual pick reveal",
  "full_analysis": "markdown body, paid tier; 2-4 short paragraphs",
  "key_factors": ["bullet 1", "bullet 2", "bullet 3"]
}
```

`point` is required for `spreads` (negative if favorite, positive if underdog) and `totals` (the over/under number); omit (set to 0) for `h2h`.

If you cannot make a confident pick on any market, return `"picks": []` and put the reason in `full_analysis`.
