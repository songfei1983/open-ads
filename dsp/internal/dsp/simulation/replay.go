// Package simulation replays prequalified, single-currency opportunities offline.
// No serving state, reservations or settlement events are created.
package simulation

import (
	"errors"
	"math"
	"math/big"
	"strconv"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
)

type Micros = domain.Micros

type Line struct {
	ID                                               string
	Budget, FixedCPM, MaxCPM, TargetCPA, ExpectedNet Micros
	ROASMilli                                        int64
}

type Opportunity struct {
	Unit          string `json:",omitempty"`
	Placement     string
	Floor, Market Micros
	// Only prequalified lines appear here. Nil means no purchase, zero means fully refunded.
	Outcomes map[string]*Micros
}

type Scenario struct {
	Experiment    *Experiment `json:",omitempty"`
	Currency      string
	Lines         []Line
	Opportunities []Opportunity
}

type Score func(string) (float64, float64, bool)

type Result struct {
	Strategy              string
	Assigned              *int `json:",omitempty"`
	Bids, Wins, Purchases int
	Spend, Revenue        Micros
	CPA, ROAS             *float64
	Winners               []string
}

func decimal(p float64) *big.Rat {
	r, _ := new(big.Rat).SetString(strconv.FormatFloat(p, 'g', -1, 64))
	return r
}

// bid floors the final CPM once, using decimal probabilities and exact arithmetic.
func bid(l Line, strategy string, ctr, cvr float64) Micros {
	if strategy == "fixed" {
		return min(l.FixedCPM, l.MaxCPM)
	}
	if !(ctr > 0 && ctr <= 1 && cvr > 0 && cvr <= 1) {
		return 0
	}
	price := new(big.Rat).Mul(decimal(ctr), decimal(cvr))
	price.Mul(price, big.NewRat(1000, 1))
	switch strategy {
	case "cpa":
		price.Mul(price, big.NewRat(int64(l.TargetCPA), 1))
	case "roas":
		if l.ROASMilli <= 0 {
			return 0
		}
		price.Mul(price, big.NewRat(int64(l.ExpectedNet), 1))
		price.Mul(price, big.NewRat(1000, l.ROASMilli))
	default:
		return 0
	}
	if price.Cmp(big.NewRat(int64(l.MaxCPM), 1)) >= 0 {
		return l.MaxCPM
	}
	return Micros(new(big.Int).Quo(price.Num(), price.Denom()).Int64())
}

func Replay(s Scenario, score Score) ([]Result, error) {
	invalid := errors.New("invalid simulation inputs")
	if len(s.Currency) != 3 || len(s.Lines) == 0 || len(s.Opportunities) == 0 || score == nil {
		return nil, invalid
	}
	for _, c := range s.Currency {
		if c < 'A' || c > 'Z' {
			return nil, invalid
		}
	}
	lines, err := indexLines(s.Lines, invalid)
	if err != nil {
		return nil, err
	}
	scores, err := scoreOpportunities(s.Opportunities, lines, score, invalid)
	if err != nil {
		return nil, err
	}
	var assignments []string
	if s.Experiment != nil {
		var err error
		assignments, err = s.Experiment.assign(s.Opportunities)
		if err != nil {
			return nil, err
		}
	}
	results := make([]Result, 0, 3)
	for _, strategy := range []string{"fixed", "cpa", "roas"} {
		r, err := replayStrategy(s.Opportunities, lines, strategy, scores, assignments)
		if err != nil {
			return nil, err
		}
		results = append(results, r)
	}
	return results, nil
}

func indexLines(input []Line, invalid error) (map[string]Line, error) {
	lines := make(map[string]Line, len(input))
	for _, l := range input {
		if l.ID == "" || lines[l.ID].ID != "" || l.Budget < 0 || l.FixedCPM <= 0 || l.MaxCPM <= 0 || l.TargetCPA <= 0 || l.ExpectedNet < 0 || l.ROASMilli <= 0 {
			return nil, invalid
		}
		lines[l.ID] = l
	}
	return lines, nil
}

type prediction struct{ ctr, cvr float64 }

func scoreOpportunities(opportunities []Opportunity, lines map[string]Line, score Score, invalid error) ([]prediction, error) {
	scores := make([]prediction, len(opportunities))
	for i, o := range opportunities {
		if o.Floor < 0 || o.Market < 0 {
			return nil, invalid
		}
		for id, v := range o.Outcomes {
			if _, ok := lines[id]; !ok || (v != nil && *v < 0) {
				return nil, invalid
			}
		}
		ctr, cvr, ok := score(o.Placement)
		if !ok || !(ctr >= 0 && ctr <= 1 && cvr >= 0 && cvr <= 1) {
			return nil, errors.New("invalid placement or prediction")
		}
		scores[i] = prediction{ctr, cvr}
	}
	return scores, nil
}

func chooseWinner(o Opportunity, lines map[string]Line, remaining map[string]Micros, strategy string, score prediction) (string, Micros, Micros, error) {
	var best, cost Micros
	var winner string
	for id := range o.Outcomes {
		p := bid(lines[id], strategy, score.ctr, score.cvr)
		if p <= 0 || p < o.Floor || p < best || (p == best && id > winner) {
			continue
		}
		risk, err := domain.CalculateSpendFromCPM(p, 1)
		if err != nil {
			return "", 0, 0, err
		}
		risk = max(risk, 1)
		if risk > remaining[id] {
			continue
		}
		winner, best, cost = id, p, risk
	}
	return winner, best, cost, nil
}

func replayStrategy(opportunities []Opportunity, lines map[string]Line, strategy string, scores []prediction, assignments []string) (Result, error) {
	remaining := make(map[string]Micros, len(lines))
	for id, l := range lines {
		remaining[id] = l.Budget
	}
	r := Result{Strategy: strategy, Winners: make([]string, len(opportunities))}
	if assignments != nil {
		r.Assigned = new(int)
	}
	for i, o := range opportunities {
		if assignments != nil {
			if assignments[i] != strategy {
				continue
			}
			(*r.Assigned)++
		}
		winner, best, cost, err := chooseWinner(o, lines, remaining, strategy, scores[i])
		if err != nil {
			return Result{}, err
		}
		if winner == "" {
			continue
		}
		r.Bids++
		if best < o.Market {
			continue
		}
		remaining[winner] -= cost
		r.Winners[i] = winner
		r.Wins++
		var net Micros
		if value := o.Outcomes[winner]; value != nil {
			net = *value
			r.Purchases++
		}
		if r.Spend > math.MaxInt64-cost || r.Revenue > math.MaxInt64-net {
			return Result{}, errors.New("simulation totals overflow")
		}
		r.Spend += cost
		r.Revenue += net

	}
	if r.Purchases > 0 {
		v := float64(r.Spend) / float64(r.Purchases) / 1e6
		r.CPA = &v
	}
	if r.Spend > 0 {
		v := float64(r.Revenue) / float64(r.Spend)
		r.ROAS = &v
	}
	return r, nil
}
