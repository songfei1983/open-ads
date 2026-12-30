//go:build qualitylive

package quality

import (
	"errors"
	"math"
	"time"
)

// Truth is explicit: missing is never a negative. Union also denotes a
// double-positive label. Labels are supplied independently of the decision.
type Truth uint8

const (
	Missing       Truth = 0
	Clean         Truth = 1
	General       Truth = 2
	Sophisticated Truth = 4
	Union         Truth = General | Sophisticated
)

var errStudy = errors.New("invalid synthetic holdout")

type SamplingDay struct {
	Population, Sample int
	Probability        float64
}
type Cluster struct {
	Source Ref
	Size   uint16
	Days   [28]SamplingDay
}
type Holdout struct {
	Tenant                        Ref
	Version                       uint64
	Frozen, DevelopmentEnd, Start time.Time
	Development                   []Ref
	Clusters                      []Cluster
}
type LabeledDecision struct {
	Decision                   Decision
	Source                     Ref
	First, Second, Adjudicated Truth
}
type Layer struct {
	Size uint16
	Week int
}
type Confusion struct{ TP, FP, TN, FN float64 }
type Estimate struct {
	Value, Lower, Upper float64
	Known, CIValid      bool
}
type Metrics struct {
	Confusion                                              Confusion
	Precision, Recall, FPR, Rate                           Estimate
	PPV                                                    [3]Estimate
	Clusters, Sample, PredictedPositive, Negative, Missing int
	MinimumMet, BoundsMet                                  bool
}
type Breakdown map[Truth]Metrics

// PowerDesign records the preregistered alternative, not a simulation result.
// No independent pilot is available in the synthetic runner.
type PowerDesign struct {
	Simulations                  int
	Precision, FPR, JointMinimum float64
}

// Assessment is descriptive. Counts and PPV are estimates for the supplied
// synthetic design; minimums use raw (never inverse-weighted) sample counts.
// PPV entries correspond to 0.1%, 1% and 5% hypothetical prevalence.
type Assessment struct {
	Sampling                 []Cluster
	Power                    PowerDesign
	All                      Breakdown
	Layers                   map[Layer]Breakdown
	Review, Unknown, Missing int
	Blocked, PowerProven     bool
}

type tally struct {
	Confusion
	sample, predicted, negative, missing int
}
type sourceTotals struct {
	plan  Cluster
	seen  [28]int
	weeks [4][3]tally
}

func (h Holdout) validWindow() bool {
	if h.Tenant == (Ref{}) || h.Version == 0 || h.Start.IsZero() || h.Start.Location() != time.UTC || h.Start != h.Start.Truncate(24*time.Hour) {
		return false
	}
	if h.Frozen.IsZero() || h.DevelopmentEnd.IsZero() || h.DevelopmentEnd.After(h.Frozen) || h.Frozen.After(h.Start) || len(h.Clusters) == 0 {
		return false
	}
	return len(h.Development) > 0
}
func (h Holdout) design() (map[Ref]*sourceTotals, error) {
	if !h.validWindow() {
		return nil, errStudy
	}
	sources := make(map[Ref]*sourceTotals, len(h.Clusters))
	for _, c := range h.Clusters {
		if c.Source == (Ref{}) || c.Size == 0 || sources[c.Source] != nil {
			return nil, errStudy
		}
		for _, d := range c.Days {
			if !d.valid() {
				return nil, errStudy
			}
		}
		sources[c.Source] = &sourceTotals{plan: c}
	}
	for _, id := range h.Development {
		if id == (Ref{}) || sources[id] != nil {
			return nil, errStudy
		}
	}
	return sources, nil
}

func (d SamplingDay) valid() bool {
	if d.Sample < 0 || d.Population < d.Sample || !(d.Probability > 0 && d.Probability <= 1) {
		return false
	}
	if d.Probability == 1 && d.Sample != d.Population {
		return false
	}
	return !math.IsInf(1/d.Probability, 0)
}

func (r LabeledDecision) truth() (Truth, error) {
	for _, v := range []Truth{r.First, r.Second, r.Adjudicated} {
		switch v {
		case Missing, Clean, General, Sophisticated, Union:
		default:
			return Missing, errStudy
		}
	}
	if r.First == Missing || r.Second == Missing {
		return Missing, nil
	}
	if r.First != r.Second {
		return r.Adjudicated, nil
	}
	if r.Adjudicated != Missing && r.Adjudicated != r.First {
		return Missing, errStudy
	}
	return r.First, nil
}

func (h Holdout) accept(d Decision) bool {
	if d.Scope.Tenant != h.Tenant || !d.Scope.valid() || d.EventRef == (Ref{}) || d.Duplicate || d.Version != h.Version {
		return false
	}
	if d.ObservedAt.Before(h.Start) || !d.ObservedAt.Before(h.Start.AddDate(0, 0, 28)) {
		return false
	}
	switch d.Outcome {
	case Allow, Review, Unknown:
		return true
	case Block:
		return len(d.GIVT)+len(d.SIVT) > 0
	}
	return false
}

func (s *sourceTotals) record(day int, d Decision, label Truth) {
	weight := 1 / s.plan.Days[day].Probability
	for i, family := range []Truth{General, Sophisticated, Union} {
		t := &s.weeks[day/7][i]
		t.sample++
		if label == Missing {
			t.missing++
			continue
		}
		positive := label&family != 0
		block := d.Outcome == Block && ((family&General != 0 && len(d.GIVT) > 0) || (family&Sophisticated != 0 && len(d.SIVT) > 0))
		t.add(block, positive, weight)
	}
}
func (t *tally) add(block, positive bool, w float64) {
	if block {
		t.predicted++
	}
	if !positive {
		t.negative++
	}
	switch {
	case block && positive:
		t.TP += w
	case block:
		t.FP += w
	case positive:
		t.FN += w
	default:
		t.TN += w
	}
}

// EvaluateSynthetic never enables blocking. No authorized independent pilot
// or power simulation is implied by a successful synthetic calculation.
func EvaluateSynthetic(h Holdout, rows []LabeledDecision) (Assessment, error) {
	sources, err := h.design()
	if err != nil {
		return Assessment{Blocked: true}, err
	}
	a := Assessment{
		Blocked: true, Layers: map[Layer]Breakdown{},
		Power:    PowerDesign{Simulations: 10000, Precision: .997, FPR: .001, JointMinimum: .90},
		Sampling: append([]Cluster(nil), h.Clusters...),
	}
	seen := make(map[Ref]bool, len(rows))
	for _, r := range rows {
		d, s := r.Decision, sources[r.Source]
		label, err := r.truth()
		if s == nil || err != nil || !h.accept(d) || seen[d.EventRef] {
			return Assessment{Blocked: true}, errStudy
		}
		seen[d.EventRef] = true
		day := int(d.ObservedAt.Sub(h.Start) / (24 * time.Hour))
		s.seen[day]++
		s.record(day, d, label)
		if d.Outcome == Review {
			a.Review++
		}
		if d.Outcome == Unknown {
			a.Unknown++
		}
		if label == Missing {
			a.Missing++
		}
	}
	for _, s := range sources {
		for day, n := range s.seen {
			if s.plan.Days[day].Sample != n {
				return Assessment{Blocked: true}, errStudy
			}
		}
	}
	a.summarize(sources)
	if math.IsInf(a.All[Union].Confusion.total(), 0) {
		return Assessment{Blocked: true}, errStudy
	}
	return a, nil
}
