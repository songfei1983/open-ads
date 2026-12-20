package simulation

import (
	"math"
	"slices"
	"testing"
)

func TestTargets(t *testing.T) {
	l := Line{MaxCPM: 6_000_000, TargetCPA: 2_000_000, ExpectedNet: 5_000_000, ROASMilli: 2500}
	for _, mode := range []string{"cpa", "roas"} {
		for _, tc := range []struct {
			ctr, cvr float64
			want     Micros
		}{
			{0.02, 0.1, 4_000_000}, {1, 1, 6_000_000}, {0.00000000199, 0.5, 1}, {math.NaN(), 1, 0}, {1, math.Inf(1), 0}, {0, 1, 0}, {-1, 1, 0},
		} {
			if got := bid(l, mode, tc.ctr, tc.cvr); got != tc.want {
				t.Errorf("%s %v got %d", mode, tc, got)
			}
		}
	}
	l.TargetCPA = math.MaxInt64
	if bid(l, "cpa", 1, 1) != l.MaxCPM {
		t.Fatal("overflow before cap")
	}
}

func score(string) (float64, float64, bool) { return .01, .1, true }

func TestReplay(t *testing.T) {
	a := Line{ID: "a", Budget: 2, FixedCPM: 2500, MaxCPM: 2500, TargetCPA: 2500, ExpectedNet: 5000, ROASMilli: 2000}
	b := a
	b.ID = "b"
	zero := Micros(0)
	outcomes := map[string]*Micros{"a": &zero, "b": nil}
	s := Scenario{Currency: "USD", Lines: []Line{b, a}, Opportunities: []Opportunity{
		{Floor: 2501, Outcomes: outcomes}, {Market: 2501, Outcomes: outcomes}, {Market: 2500, Outcomes: outcomes},
		{Outcomes: outcomes}, {Outcomes: outcomes},
	}}
	got, err := Replay(s, score)
	if err != nil || len(got) != 3 {
		t.Fatal(err)
	}
	for _, r := range got {
		if !slices.Equal(r.Winners, []string{"", "", "a", "b", ""}) || r.Spend != 4 || r.Bids != 3 || r.Wins != 2 || r.Purchases != 1 || *r.CPA != 0.000004 || *r.ROAS != 0 {
			t.Fatal(r)
		}
	}
	// Changing future outcomes must not change selection.
	net := Micros(40000)
	outcomes["b"] = &net
	next, err := Replay(s, score)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range next {
		if !slices.Equal(got[i].Winners, r.Winners) || r.Revenue != net {
			t.Fatal(r)
		}
	}
}

func TestRejectInvalidAndOverflow(t *testing.T) {
	l := Line{ID: "a", Budget: 2, FixedCPM: 1000, MaxCPM: 1000, TargetCPA: 1000, ExpectedNet: 1000, ROASMilli: 1000}
	net := Micros(math.MaxInt64)
	o := Opportunity{Outcomes: map[string]*Micros{"a": &net}}
	s := Scenario{Currency: "USD", Lines: []Line{l}, Opportunities: []Opportunity{o, o}}
	if _, err := Replay(s, score); err == nil {
		t.Fatal("overflow")
	}
	s.Opportunities = s.Opportunities[:1]
	if _, err := Replay(s, func(string) (float64, float64, bool) { return 0, 0, false }); err == nil {
		t.Fatal("invalid model input")
	}
	s.Lines = append(s.Lines, l)
	if _, err := Replay(s, score); err == nil {
		t.Fatal("duplicate line")
	}
}

func TestNoSpend(t *testing.T) {
	l := Line{ID: "a", FixedCPM: 1, MaxCPM: 1, TargetCPA: 1, ROASMilli: 1000}
	got, err := Replay(Scenario{Currency: "USD", Lines: []Line{l}, Opportunities: []Opportunity{{Outcomes: map[string]*Micros{"a": nil}}}}, score)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range got {
		if r.CPA != nil || r.ROAS != nil || r.Bids != 0 {
			t.Fatal(r)
		}
	}
}
