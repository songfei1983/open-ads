//go:build qualitylive

package quality

import (
	"testing"
	"time"
)

func TestShadowRollback(t *testing.T) {
	e := sample()
	e.KnownBot = true
	e.Offline = Frequency
	end := now.Add(time.Minute)
	r := NewTrial(e.Scope, Shadow{Version: 1}, Shadow{Version: 2}, now, end)
	if r == nil || r.Withdraw(Scope{}, 2) || r.Withdraw(e.Scope, 1) {
		t.Fatal("scope/version")
	}
	if d := r.Observe(e, now); d.Version != 2 || d.Outcome != Block {
		t.Fatal(d)
	}
	e.Status = "duplicate"
	r.Observe(e, now)
	e.Status = "accepted"
	if !r.Withdraw(e.Scope, 2) || r.Withdraw(e.Scope, 2) {
		t.Fatal("withdrawal")
	}
	e.KnownBot = false
	if d := r.Observe(e, now); d.Version != 1 || d.Outcome != Review {
		t.Fatal(d)
	}
	e.Offline = 0
	r.Observe(e, now)
	e.Scope = Scope{}
	if d := r.Observe(e, now); d.Version != 0 || d.Outcome != Unknown {
		t.Fatal(d)
	}
	a, b := r.Counts()
	if a != (TrialCounts{Seen: 2, Unknown: 1, Suspected: 1, Review: 1, SIVT: 1}) || b != (TrialCounts{Seen: 1, GIVT: 1, SIVT: 1, Suspected: 1, WouldBlock: 1}) {
		t.Fatal(a, b)
	}
}
func TestTrialExpiry(t *testing.T) {
	e := sample()
	a, b := Shadow{Version: 1}, Shadow{Version: 2}
	end := now.Add(time.Minute)
	if NewTrial(e.Scope, b, a, now, end) != nil || NewTrial(e.Scope, a, b, end, end) != nil {
		t.Fatal("invalid")
	}
	r := NewTrial(e.Scope, a, b, now, end)
	for _, at := range []time.Time{now.Add(-1), end, now} {
		if d := r.Observe(e, at); d.Version != 1 {
			t.Fatal("expired version revived")
		}
	}
}
