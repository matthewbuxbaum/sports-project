package settle

import (
	"testing"

	"github.com/matthewbuxbaum/sports-project/internal/models"
)

func TestH2H(t *testing.T) {
	score := models.GameScore{
		Completed: true,
		HomeTeam:  "San Francisco 49ers",
		AwayTeam:  "Dallas Cowboys",
		HomeScore: 27,
		AwayScore: 17,
	}
	cases := []struct {
		pick string
		want models.Result
	}{
		{"San Francisco 49ers", models.ResultWin},
		{"Dallas Cowboys", models.ResultLoss},
		{"49ers", models.ResultWin}, // suffix match
	}
	for _, tc := range cases {
		got := Pick(models.Pick{Market: models.MarketH2H, Selection: tc.pick}, score)
		if got != tc.want {
			t.Errorf("h2h %q: got %s want %s", tc.pick, got, tc.want)
		}
	}
}

func TestSpread(t *testing.T) {
	score := models.GameScore{
		Completed: true,
		HomeTeam:  "Lakers",
		AwayTeam:  "Celtics",
		HomeScore: 110,
		AwayScore: 105,
	}
	cases := []struct {
		sel   string
		point float64
		want  models.Result
	}{
		{"Lakers", -3.5, models.ResultWin},  // -3.5: covered (won by 5)
		{"Lakers", -5, models.ResultPush},   // exact
		{"Lakers", -7, models.ResultLoss},   // didn't cover
		{"Celtics", 7, models.ResultWin},    // covered the +7
		{"Celtics", 3.5, models.ResultLoss}, // failed +3.5
	}
	for _, tc := range cases {
		p := models.Pick{Market: models.MarketSpreads, Selection: tc.sel, Point: tc.point}
		got := Pick(p, score)
		if got != tc.want {
			t.Errorf("spread %s %+v: got %s want %s", tc.sel, tc.point, got, tc.want)
		}
	}
}

func TestTotal(t *testing.T) {
	score := models.GameScore{
		Completed: true,
		HomeTeam:  "A",
		AwayTeam:  "B",
		HomeScore: 24,
		AwayScore: 21,
	}
	cases := []struct {
		sel   string
		point float64
		want  models.Result
	}{
		{"Over", 44.5, models.ResultWin},
		{"Under", 44.5, models.ResultLoss},
		{"Over", 45, models.ResultPush},
		{"Under", 50, models.ResultWin},
	}
	for _, tc := range cases {
		p := models.Pick{Market: models.MarketTotals, Selection: tc.sel, Point: tc.point}
		got := Pick(p, score)
		if got != tc.want {
			t.Errorf("total %s %+v: got %s want %s", tc.sel, tc.point, got, tc.want)
		}
	}
}

func TestPending(t *testing.T) {
	got := Pick(models.Pick{Market: models.MarketH2H, Selection: "X"}, models.GameScore{Completed: false})
	if got != models.ResultPending {
		t.Errorf("pending: got %s", got)
	}
}
