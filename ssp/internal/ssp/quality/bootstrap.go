//go:build qualitylive

package quality

import (
	"bytes"
	"math"
	"math/rand"
	"slices"
)

// Source IDs are sorted before drawing so a replay does not depend on map
// iteration. Draw once per cluster across all weeks for the overall estimate.
func (a *Assessment) summarize(sources map[Ref]*sourceTotals) {
	ids := make([]Ref, 0, len(sources))
	for id := range sources {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(x, y Ref) int { return bytes.Compare(x[:], y[:]) })
	groups := map[uint16][]*sourceTotals{}
	for _, id := range ids {
		s := sources[id]
		groups[s.plan.Size] = append(groups[s.plan.Size], s)
	}
	sizes := make([]uint16, 0, len(groups))
	for size := range groups {
		sizes = append(sizes, size)
	}
	slices.Sort(sizes)
	all := make([][]*sourceTotals, 0, len(sizes))
	for _, size := range sizes {
		group := groups[size]
		all = append(all, group)
		for week := 1; week <= 4; week++ {
			a.Layers[Layer{size, week}] = breakdown([][]*sourceTotals{group}, week)
		}
	}
	a.All = breakdown(all, 0)
}

func breakdown(groups [][]*sourceTotals, week int) Breakdown {
	result := Breakdown{}
	for i, family := range []Truth{General, Sophisticated, Union} {
		strata := make([][]Confusion, len(groups))
		var m Metrics
		for j, group := range groups {
			for _, source := range group {
				var cluster Confusion
				samples := 0
				for w, weekData := range source.weeks {
					if week != 0 && week != w+1 {
						continue
					}
					v := weekData[i]
					samples += v.sample
					m.PredictedPositive += v.predicted
					m.Negative += v.negative
					m.Missing += v.missing
					cluster.merge(v.Confusion)
				}
				if samples != 0 {
					m.Clusters++
				}
				m.Sample += samples
				m.Confusion.merge(cluster)
				strata[j] = append(strata[j], cluster)
			}
		}
		m.MinimumMet = m.minimum()
		m.estimate(strata)
		result[family] = m
	}
	return result
}

func (c *Confusion) merge(v Confusion) { c.TP += v.TP; c.FP += v.FP; c.TN += v.TN; c.FN += v.FN }

func ratio(n, d float64) Estimate {
	if d <= 0 || math.IsInf(d, 0) || math.IsNaN(d) {
		return Estimate{}
	}
	return Estimate{Known: true, Value: n / d}
}
func (c Confusion) total() float64 { return c.TP + c.FP + c.FN + c.TN }
func (c Confusion) rates() [4]Estimate {
	return [4]Estimate{ratio(c.TP, c.TP+c.FP), ratio(c.TP, c.TP+c.FN), ratio(c.FP, c.FP+c.TN), ratio(c.TP+c.FN, c.total())}
}

const bootstrapDraws = 10000

func (m *Metrics) estimate(strata [][]Confusion) {
	points := m.Confusion.rates()
	if m.Sample != 0 {
		intervals(strata, &points)
	}
	m.Precision, m.Recall, m.FPR, m.Rate = points[0], points[1], points[2], points[3]
	m.BoundsMet = m.bounds()
	if m.Recall.Known && m.FPR.Known {
		for i, p := range []float64{.001, .01, .05} {
			n := m.Recall.Value * p
			m.PPV[i] = ratio(n, n+m.FPR.Value*(1-p))
		}
	}
}

func intervals(strata [][]Confusion, points *[4]Estimate) {
	rng := rand.New(rand.NewSource(4001))
	var draws [4][]float64
	for range bootstrapDraws {
		var sample Confusion
		for _, group := range strata {
			for range group {
				sample.merge(group[rng.Intn(len(group))])
			}
		}
		for i, v := range sample.rates() {
			if v.Known {
				draws[i] = append(draws[i], v.Value)
			}
		}
	}
	// Nearest-rank percentiles. Never discard undefined replicates to
	// manufacture a usable interval or accept a point-mass interval.
	for i, values := range draws {
		if len(values) != bootstrapDraws {
			continue
		}
		slices.Sort(values)
		p := &points[i]
		p.Lower, p.Upper = values[249], values[9749]
		p.CIValid = p.Known && p.Lower < p.Upper
	}
}

func (m Metrics) minimum() bool {
	return m.Missing == 0 && m.Clusters >= 100 && m.PredictedPositive >= 5000 && m.Negative >= 10000
}
func (m Metrics) bounds() bool {
	return m.Missing == 0 && m.Precision.CIValid && m.FPR.CIValid && m.Precision.Lower >= .99 && m.FPR.Upper <= .005
}
