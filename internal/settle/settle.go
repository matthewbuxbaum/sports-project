// Package settle decides whether a pick won, lost, or pushed once the final
// score is known. Pure logic, fully unit-testable.
package settle

import (
	"strings"

	"github.com/matthewbuxbaum/sports-project/internal/models"
)

// Pick returns the result of a single pick given the final score. Push for
// spreads/totals when the line lands exactly. Returns Pending if the game
// hasn't completed.
func Pick(p models.Pick, score models.GameScore) models.Result {
	if !score.Completed {
		return models.ResultPending
	}
	switch p.Market {
	case models.MarketH2H:
		return settleH2H(p.Selection, score)
	case models.MarketSpreads:
		return settleSpread(p.Selection, p.Point, score)
	case models.MarketTotals:
		return settleTotal(p.Selection, p.Point, score)
	default:
		return models.ResultPending
	}
}

func settleH2H(selection string, s models.GameScore) models.Result {
	winner := s.Winner()
	if winner == "" {
		return models.ResultPush // tie counts as push for moneyline
	}
	if teamMatch(selection, winner) {
		return models.ResultWin
	}
	return models.ResultLoss
}

// settleSpread: selection is a team name; point is the spread (negative if
// favored). The team's "covered" margin is its actual margin + point.
func settleSpread(selection string, point float64, s models.GameScore) models.Result {
	var teamScore, oppScore int
	switch {
	case teamMatch(selection, s.HomeTeam):
		teamScore, oppScore = s.HomeScore, s.AwayScore
	case teamMatch(selection, s.AwayTeam):
		teamScore, oppScore = s.AwayScore, s.HomeScore
	default:
		return models.ResultLoss
	}
	margin := float64(teamScore-oppScore) + point
	switch {
	case margin > 0:
		return models.ResultWin
	case margin < 0:
		return models.ResultLoss
	default:
		return models.ResultPush
	}
}

// settleTotal: selection is "Over"/"Under"; point is the total.
func settleTotal(selection string, point float64, s models.GameScore) models.Result {
	total := float64(s.HomeScore + s.AwayScore)
	switch {
	case total > point:
		if strings.EqualFold(selection, "over") {
			return models.ResultWin
		}
		return models.ResultLoss
	case total < point:
		if strings.EqualFold(selection, "under") {
			return models.ResultWin
		}
		return models.ResultLoss
	default:
		return models.ResultPush
	}
}

func teamMatch(a, b string) bool {
	na := strings.ToLower(strings.TrimSpace(a))
	nb := strings.ToLower(strings.TrimSpace(b))
	if na == nb {
		return true
	}
	return strings.HasSuffix(na, nb) || strings.HasSuffix(nb, na)
}
