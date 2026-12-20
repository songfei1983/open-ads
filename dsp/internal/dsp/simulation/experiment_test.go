package simulation

import (
	"fmt"
	"slices"
	"testing"
)

func TestExperiment(t *testing.T) {
	e := Experiment{"demo", 5000, 2500, 2500}
	events := make([]Opportunity, 10000)
	for i := range events {
		events[i] = Opportunity{Unit: fmt.Sprint(i), Outcomes: map[string]*Micros{"a": nil}}
	}
	groups, err := e.assign(events)
	if err != nil {
		t.Fatal(err)
	}
	slices.Reverse(events)
	again, err := e.assign(events)
	slices.Reverse(again)
	if err != nil || !slices.Equal(groups, again) {
		t.Fatal("unstable assignment")
	}
	s := Scenario{Experiment: &e, Currency: "USD", Opportunities: events, Lines: []Line{{ID: "a", Budget: 1, FixedCPM: 1000, MaxCPM: 1000, TargetCPA: 1000, ExpectedNet: 1000, ROASMilli: 1000}}}
	results, err := Replay(s, score)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for i, r := range results {
		total += *r.Assigned
		want := []int{5000, 2500, 2500}[i]
		if *r.Assigned < want-250 || *r.Assigned > want+250 || r.Wins != 1 || r.Spend != 1 {
			t.Fatal(r.Strategy, *r.Assigned, r.Wins)
		}
	}
	if total != len(events) {
		t.Fatal(total)
	}
	events[0].Unit = ""
	if _, err = e.assign(events); err == nil {
		t.Fatal("accepted missing unit")
	}
	e.Fixed++
	if _, err = e.assign(events[1:]); err == nil {
		t.Fatal("invalid weights")
	}
}
