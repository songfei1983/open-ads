//go:build projectionlive && financeprojection

package watermark

import (
	"testing"
	"time"
)

func TestPair(t *testing.T) {
	start := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	cut := Cut{"00000000000000000000000000000001", 3, 3}
	expected := Pair{
		Supply: SealBinding{cut.Tenant, "ssp", start, start.Add(24 * time.Hour), 3, 3},
		Demand: SealBinding{cut.Tenant, "dsp", start, start.Add(24 * time.Hour), 3, 4},
	}
	if expected.Check(cut, expected) != Confirmed {
		t.Fatal("independent revisions")
	}
	for _, mutate := range []func(*Pair){
		func(p *Pair) { p.Supply.Tenant = "00000000000000000000000000000002" },
		func(p *Pair) { p.Supply.Source = "dsp" },
		func(p *Pair) { p.Demand.Source = "ssp" },
		func(p *Pair) { p.Demand.End = p.Demand.End.Add(time.Hour) },
		func(p *Pair) { p.Demand.Start = p.Demand.Start.Add(time.Hour) },
		func(p *Pair) { p.Supply.Tail++ },
		func(p *Pair) { p.Demand.Tail++ },
	} {
		bad := expected
		mutate(&bad)
		if bad.Check(cut, bad) == Confirmed {
			t.Fatal("inconsistent scope")
		}
	}
	live := expected
	live.Demand.Revision++
	if expected.Check(cut, live) != Pending {
		t.Fatal("late revision without tail change")
	}
	live = expected
	live.Supply = SealBinding{}
	if expected.Check(cut, live) != Pending {
		t.Fatal("missing supply")
	}
}
