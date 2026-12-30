package quality

import (
	"testing"
	"time"
)

func TestBannerObservation(t *testing.T) {
	e := sample()
	r := Request{Scope: e.Scope, EventRef: e.EventRef, MeasurementID: Ref{7}, PolicyVersion: 1, Provider: "synthetic", Format: "web_banner"}
	for _, s := range []State{Measurable, Viewable, NotViewable, Unmeasurable} {
		reason := "sample"
		if s == Unmeasurable {
			reason = "observer_unavailable"
		}
		v := Banner{State: s, Reason: reason, Booked: now, Evidence: Ref{8}, Received: now.Add(time.Second)}
		m, err := Verify(t.Context(), v, r, v.Received)
		if err != nil || m.State != s || m.ObservedAt.Location() != time.UTC || m.ExpiresAt != now.Add(30*time.Second) {
			t.Fatal("invalid sample", err)
		}
		for _, delta := range []time.Duration{-1, 30 * time.Second} {
			v.Received = now.Add(delta)
			if _, err := Verify(t.Context(), v, r, v.Received); err == nil {
				t.Fatal("out of window")
			}
		}
	}
}

func TestRates(t *testing.T) {
	if v, m := (Counts{}).Rates(); v != nil || m != nil {
		t.Fatal("empty is unknown")
	}
	if v, m := (Counts{Booked: 3}).Rates(); v != nil || m == nil || *m != 0 {
		t.Fatal("nothing measurable")
	}
	v, m := (Counts{Booked: 8, Measured: 4, Viewed: 1}).Rates()
	if v == nil || m == nil || *v != 0.25 || *m != 0.5 {
		t.Fatal("wrong denominator")
	}
	if v, m := (Counts{Booked: 1, Measured: 2}).Rates(); v != nil || m != nil {
		t.Fatal("invalid counts")
	}
}
