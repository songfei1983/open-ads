//go:build qualitylive

package quality

import (
	"math"
	"reflect"
	"testing"
	"time"
)

func study() (Holdout, []LabeledDecision) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	h := Holdout{Tenant: Ref{1}, Start: start, Frozen: start.Add(-time.Hour), DevelopmentEnd: start.Add(-time.Hour), Development: []Ref{{99}}, Version: 3}
	var rows []LabeledDecision
	for i := 0; i < 4; i++ {
		cluster := Cluster{Source: Ref{byte(i + 1)}, Size: 1}
		for day := range cluster.Days {
			cell := SamplingDay{Population: 1, Sample: 1, Probability: 1}
			if i == 1 {
				cell = SamplingDay{Population: 4, Sample: 1, Probability: .25}
			}
			cluster.Days[day] = cell
			event := Event{Scope: Scope{Tenant: h.Tenant, Property: cluster.Source}, ObservedAt: start.AddDate(0, 0, day), EventRef: Ref{byte(i + 1), byte(day + 1)}, Status: "accepted", Evidence: Ref{44}, KnownBot: i < 2, Offline: 0}
			if i == 2 {
				event.Offline = Frequency
			}
			decision := Shadow{Version: h.Version}.Evaluate(event, event.ObservedAt)
			label := []Truth{General, Clean, Sophisticated, Clean}[i]
			rows = append(rows, LabeledDecision{Decision: decision, Source: cluster.Source, First: label, Second: label})
		}
		h.Clusters = append(h.Clusters, cluster)
	}
	return h, rows
}

func TestSyntheticHoldout(t *testing.T) {
	h, rows := study()
	got, err := EvaluateSynthetic(h, rows)
	if err != nil {
		t.Fatal(err)
	}
	checkWeighted(t, got)
	t.Logf("weighted %+v precision=%g recall=%g FPR=%g blocked=%t", got.All[Union].Confusion, got.All[Union].Precision.Value, got.All[Union].Recall.Value, got.All[Union].FPR.Value, got.Blocked)
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	repeat, err := EvaluateSynthetic(h, rows)
	if err != nil || !reflect.DeepEqual(got, repeat) {
		t.Fatal("unstable replay")
	}
}

func TestStudyRejectsLeakage(t *testing.T) {
	for name, edit := range map[string]func(*Holdout, []LabeledDecision){
		"source":         func(h *Holdout, r []LabeledDecision) { h.Development[0] = r[0].Source },
		"time":           func(h *Holdout, r []LabeledDecision) { r[0].Decision.ObservedAt = h.Start.AddDate(0, 0, 28) },
		"late freeze":    func(h *Holdout, _ []LabeledDecision) { h.Frozen = h.Start.Add(time.Hour) },
		"training":       func(h *Holdout, _ []LabeledDecision) { h.DevelopmentEnd = h.Start.Add(time.Hour) },
		"tenant":         func(_ *Holdout, r []LabeledDecision) { r[0].Decision.Scope.Tenant[0]++ },
		"version":        func(_ *Holdout, r []LabeledDecision) { r[0].Decision.Version++ },
		"replay":         func(_ *Holdout, r []LabeledDecision) { r[0].Decision.Duplicate = true },
		"duplicate":      func(_ *Holdout, r []LabeledDecision) { r[1].Decision.EventRef = r[0].Decision.EventRef },
		"nan":            func(h *Holdout, _ []LabeledDecision) { h.Clusters[0].Days[0].Probability = math.NaN() },
		"zero":           func(h *Holdout, _ []LabeledDecision) { h.Clusters[0].Days[0].Probability = 0 },
		"missing sample": func(h *Holdout, _ []LabeledDecision) { h.Clusters[0].Days[0].Sample = 0 },
		"unregistered":   func(_ *Holdout, r []LabeledDecision) { r[0].Source = Ref{88} },
		"class":          func(_ *Holdout, r []LabeledDecision) { r[0].First = 9 },
	} {
		t.Run(name, func(t *testing.T) {
			h, r := study()
			edit(&h, r)
			if invalid, err := EvaluateSynthetic(h, r); err == nil || !invalid.Blocked {
				t.Fatal("accepted")
			}
		})
	}
}

func checkWeighted(t *testing.T, got Assessment) {
	t.Helper()
	m := got.All[Union]
	if m.Confusion != (Confusion{TP: 28, FP: 112, FN: 28, TN: 28}) || m.Precision.Value != .2 || m.Recall.Value != .5 || m.FPR.Value != .8 || m.Rate.Value != 2.0/7 {
		t.Fatalf("weighted %+v", m)
	}
	if got.All[General].Confusion.FN != 0 || got.All[Sophisticated].Confusion.FN != 28 || got.All[Sophisticated].Confusion.FP != 0 {
		t.Fatal("family split")
	}
	checkLimits(t, got, m)
}
func checkLimits(t *testing.T, got Assessment, m Metrics) {
	t.Helper()
	if got.Review != 28 || got.Unknown != 28 || got.Missing != 0 || !got.Blocked || got.PowerProven || m.MinimumMet || m.Precision.CIValid {
		t.Fatal("unsafe inference")
	}
	if len(got.Layers) != 4 || got.Layers[Layer{1, 4}][Union].Confusion.FP != 28 {
		t.Fatal("week split")
	}
	if math.Abs(m.PPV[1].Value-.005/(.005+.792)) > 1e-12 {
		t.Fatal("sensitivity")
	}
}

func TestHoldoutAdjudication(t *testing.T) {
	h, r := study()
	r[0].Second = Missing
	r[1].Second = Clean
	r[2].Second = Clean
	r[2].Adjudicated = Union
	got, err := EvaluateSynthetic(h, r)
	if err != nil || got.Missing != 2 || !got.Blocked || got.All[Union].Confusion.TP != 26 || got.All[Sophisticated].Confusion.FN != 29 {
		t.Fatal("missing or disputed labels counted as clean", err)
	}
	if got.Power != (PowerDesign{10000, .997, .001, .9}) || got.PowerProven {
		t.Fatal("power claim")
	}
	r[3].Adjudicated = Clean
	if _, err = EvaluateSynthetic(h, r); err == nil {
		t.Fatal("overrode agreement")
	}
}

func TestClusterIntervals(t *testing.T) {
	// Each stratum contributes exactly one complete draw per registered cluster.
	// Two equal-sized opposite clusters and a fixed clean stratum yield three
	// possible confusion matrices, not individually resampled impressions.
	a := Confusion{TP: 50, TN: 100}
	b := Confusion{FP: 50, FN: 100}
	c := Confusion{TN: 200}
	m := Metrics{Confusion: Confusion{TP: 50, TN: 300, FP: 50, FN: 100}, Sample: 500}
	m.estimate([][]Confusion{{a, b}, {c}})
	if !m.Precision.CIValid || m.Precision.Lower != 0 || m.Precision.Upper != 1 || m.FPR.Upper != 1.0/3 || m.BoundsMet {
		t.Fatalf("interval %+v", m)
	}
	var perfect Metrics
	perfect.Sample = 150
	perfect.Confusion = a
	perfect.estimate([][]Confusion{{a}})
	if perfect.Precision.CIValid || perfect.BoundsMet {
		t.Fatal("degenerate interval")
	}
}

func TestEmptyLayer(t *testing.T) {
	h, rows := study()
	empty := Cluster{Source: Ref{8}, Size: 2}
	for i := range empty.Days {
		empty.Days[i].Probability = 1
	}
	h.Clusters = append(h.Clusters, empty)
	got, err := EvaluateSynthetic(h, rows)
	m := got.Layers[Layer{2, 1}][Union]
	if err != nil || m.Sample != 0 || m.Rate.Known || m.Precision.Known || m.PPV[0].Known || !got.Blocked {
		t.Fatal("empty layer", err)
	}
}

func TestPreregisteredBoundaries(t *testing.T) {
	base := Metrics{Clusters: 100, PredictedPositive: 5000, Negative: 10000,
		Precision: Estimate{Known: true, CIValid: true, Lower: .99, Upper: .999},
		FPR:       Estimate{Known: true, CIValid: true, Lower: .001, Upper: .005}}
	if !base.minimum() || !base.bounds() {
		t.Fatal("inclusive boundaries")
	}
	for _, edit := range []func(*Metrics){
		func(m *Metrics) { m.Clusters-- }, func(m *Metrics) { m.PredictedPositive-- }, func(m *Metrics) { m.Negative-- },
		func(m *Metrics) { m.Precision.Lower = math.Nextafter(.99, 0) }, func(m *Metrics) { m.FPR.Upper = math.Nextafter(.005, 1) },
		func(m *Metrics) { m.Missing++ }, func(m *Metrics) { m.FPR.CIValid = false },
	} {
		m := base
		edit(&m)
		if m.minimum() && m.bounds() {
			t.Fatal("failed threshold accepted")
		}
	}
}

func TestHoldoutInvalidDesign(t *testing.T) {
	for _, edit := range []func(*Holdout){
		func(h *Holdout) { h.Start = h.Start.Add(time.Minute) },
		func(h *Holdout) { h.Clusters[0].Size = 0 },
		func(h *Holdout) { h.Clusters[1].Source = h.Clusters[0].Source },
		func(h *Holdout) { h.Clusters[0].Days[0].Population = 2 },
		func(h *Holdout) { h.Clusters[1].Days[0].Sample = 2 },
		func(h *Holdout) { h.Clusters[1].Days[0].Probability = math.SmallestNonzeroFloat64 },
	} {
		h, r := study()
		edit(&h)
		if invalid, err := EvaluateSynthetic(h, r); err == nil || !invalid.Blocked {
			t.Fatal("invalid plan")
		}
	}
}
