package frequency

import (
	"testing"
	"time"
)

func request() Request {
	return Request{
		Bid:           Bid{Tenant: ID{1}, Subject: [32]byte{2}, Opportunity: ID{3}, Auction: ID{4}, Imp: ID{5}, Bid: ID{6}},
		PolicyVersion: 7, Generation: 8, Zone: "UTC", Earliest: time.Date(2026, 1, 1, 23, 59, 0, 0, time.UTC),
		Deadline: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), Grace: time.Minute,
		Limits: []Limit{{LineItem, ID{9}, 3}, {Advertiser, ID{9}, 4}, {Campaign, ID{10}, 5}},
	}
}
func TestStablePlan(t *testing.T) {
	r := request()
	p, err := Build(r)
	if err != nil || len(p.Holds()) != 3 {
		t.Fatal(err)
	}
	r.Skew = time.Second
	both, err := Build(r)
	if err != nil || len(both.Holds()) != 6 {
		t.Fatal(err)
	}
	at := r.Deadline
	actual, err := both.Actual(at)
	if err != nil || len(actual) != 3 || actual[0].Key.Start != at || actual[0].Key.Level != Advertiser {
		t.Fatal("actual window")
	}
	for _, bad := range []time.Time{r.Earliest.Add(-2 * time.Second), at.Add(r.Skew), both.PendingAt()} {
		if _, err = both.Actual(bad); err == nil {
			t.Fatal("invalid acceptance")
		}
	}
	if !both.PendingAt().Equal(at.Add(r.Skew + r.Grace)) {
		t.Fatal("grace")
	}
}
func TestStableCounters(t *testing.T) {
	r := request()
	r.Skew = time.Second
	both, err := Build(r)
	if err != nil {
		t.Fatal(err)
	}
	r.Generation++
	r.PolicyVersion++
	r.Bid.Bid[0]++
	r.Limits[0].Cap = 1
	next, err := Build(r)
	if err != nil {
		t.Fatal(err)
	}
	for i, h := range both.Holds() {
		if h.Key != next.Holds()[i].Key || h.ID == next.Holds()[i].ID {
			t.Fatal("counter reset or hold reuse")
		}
	}
	copyOfPlan := both.Holds()
	copyOfPlan[0].Cap = 0
	if both.Holds()[0].Cap != 4 || both.Holds()[5].Cap != 3 {
		t.Fatal("alias")
	}
}
func TestCalendar(t *testing.T) {
	for _, tc := range []struct {
		month      time.Month
		day, hours int
	}{{3, 8, 23}, {11, 1, 25}} {
		r := request()
		r.Zone = "America/New_York"
		r.Earliest = time.Date(2026, tc.month, tc.day, 5, 30, 0, 0, time.UTC)
		r.Deadline = r.Earliest.Add(2 * time.Hour)
		p, err := Build(r)
		if err != nil || len(p.Holds()) != 3 {
			t.Fatal(err)
		}
		k := p.Holds()[0].Key
		if k.End.Sub(k.Start) != time.Duration(tc.hours)*time.Hour {
			t.Fatal("DST")
		}
	}
}
func TestRejectUnsafe(t *testing.T) {
	for i, edit := range []func(*Request){
		func(r *Request) { r.Subject = [32]byte{} }, func(r *Request) { r.Imp = ID{} }, func(r *Request) { r.Generation = 0 },
		func(r *Request) { r.PolicyVersion = 0 }, func(r *Request) { r.Zone = "Local" }, func(r *Request) { r.Zone = "Invalid/Zone" },
		func(r *Request) { r.Deadline = r.Earliest }, func(r *Request) { r.Deadline = r.Deadline.Add(25 * time.Hour) },
		func(r *Request) { r.Skew = -1 }, func(r *Request) { r.Grace = -1 }, func(r *Request) { r.Limits = nil },
		func(r *Request) { r.Limits[0].Level = Campaign }, func(r *Request) { r.Limits[1].Cap = 0 },
		func(r *Request) { r.Limits[0].Resource = ID{} }, func(r *Request) { r.Limits[0].Level = 0 },
	} {
		r := request()
		edit(&r)
		if p, err := Build(r); err == nil || len(p.Holds()) != 0 {
			t.Fatalf("case %d", i)
		}
	}
}
