package quality

import (
	"context"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/schain"
)

var now = time.Unix(1800000000, 0).UTC()

func sample() Event {
	return Event{Scope: Scope{Tenant: Ref{1}, Property: Ref{2}}, EventRef: Ref{3}, Evidence: Ref{4}, ObservedAt: now, Status: "accepted"}
}

func TestShadow(t *testing.T) {
	var evaluator QualityEvaluator = Shadow{Version: 7}
	for _, tc := range []struct {
		name       string
		edit       func(*Event)
		want       Outcome
		givt, sivt int
	}{
		{"unknown", func(*Event) {}, Unknown, 0, 0},
		{"bot", func(e *Event) { e.KnownBot = true }, Block, 1, 0},
		{"mixed", func(e *Event) { e.KnownBot = true; e.ProtocolFault = true; e.Offline = Frequency | CrossSource }, Block, 2, 2},
		{"anomaly", func(e *Event) { e.Offline = AbnormalRepeat | DeviceDeclaration }, Review, 0, 2},
		{"replay", func(e *Event) { e.Status = "duplicate"; e.KnownBot = true; e.Offline = AbnormalRepeat }, Unknown, 0, 0},
		{"bad state", func(e *Event) { e.Status = "rejected"; e.KnownBot = true }, Unknown, 0, 0},
		{"future", func(e *Event) { e.ObservedAt = now.Add(time.Second); e.KnownBot = true }, Unknown, 0, 0},
		{"expired", func(e *Event) { e.ObservedAt = now.Add(-5 * time.Minute); e.KnownBot = true }, Unknown, 0, 0},
		{"no evidence", func(e *Event) { e.Evidence = Ref{}; e.KnownBot = true }, Unknown, 0, 0},
		{"unrecognized", func(e *Event) { e.Offline = 128 }, Unknown, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := sample()
			tc.edit(&e)
			d := evaluator.Evaluate(e, now)
			if d.Outcome != tc.want || len(d.GIVT) != tc.givt || len(d.SIVT) != tc.sivt || d.Duplicate != (e.Status == "duplicate") {
				t.Fatalf("%+v", d)
			}
			if tc.want != Unknown && (d.Version != 7 || d.Evidence != e.Evidence || d.EventRef != e.EventRef || d.ObservedAt != now || d.ExpiresAt != now.Add(5*time.Minute)) {
				t.Fatal("invalid metadata")
			}
		})
	}
}

func fixture(t *testing.T) (Event, Manifest) {
	t.Helper()
	e := sample()
	r, err := schain.Read([]byte(`{"imp":[{}],"source":{"schain":{"ver":"1.0","complete":1,"nodes":[{"asi":"a.test","sid":"1","hp":1},{"asi":"b.test","sid":"2","hp":1}]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	e.Supply = r
	return e, Manifest{Scope: e.Scope, Version: 9, Evidence: Ref{8}, AsOf: now, ExpiresAt: now.Add(time.Minute), Path: append([]schain.Node(nil), r.Chain.Nodes...), Ads: []Seller{{"a.test", "1"}}, Sellers: []Seller{{"a.test", "1"}, {"b.test", "2"}}}
}

func TestLocalSupply(t *testing.T) {
	e, m := fixture(t)
	s := Shadow{Version: 7, Supply: NewSnapshot(m)}
	m.Path[0].SID = "changed"
	m.Sellers[0].SID = "changed"
	m.Ads[0].SID = "changed"
	d := s.Evaluate(e, now)
	if d.Outcome != Allow || d.Supply.Version != 9 || d.Supply.Evidence != m.Evidence || d.ExpiresAt != m.ExpiresAt || e.Supply.Trust != "unknown" {
		t.Fatalf("%+v", d)
	}
	e.Offline = Frequency
	if s.Evaluate(e, now).Outcome != Review {
		t.Fatal("offline risk lost")
	}
	e.Scope.Tenant = Ref{9}
	if s.Evaluate(e, now).Supply.State != Unverified {
		t.Fatal("tenant leak")
	}
}

func TestSupplyBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Event, *Manifest)
		want Trust
	}{
		{"expired", func(_ *Event, m *Manifest) { m.ExpiresAt = now }, Unverified},
		{"unavailable", func(_ *Event, m *Manifest) { m.Ads = nil }, Unverified},
		{"missing seller list", func(_ *Event, m *Manifest) { m.Sellers = nil }, Unverified},
		{"forged", func(e *Event, _ *Manifest) { e.Supply.Chain.Nodes[1].SID = "1" }, Unauthorized},
		{"reordered", func(e *Event, _ *Manifest) { n := e.Supply.Chain.Nodes; n[0], n[1] = n[1], n[0] }, Unauthorized},
		{"missing seller", func(_ *Event, m *Manifest) { m.Sellers = m.Sellers[:1] }, Unauthorized},
		{"ads mismatch", func(_ *Event, m *Manifest) { m.Ads[0].SID = "2" }, Unauthorized},
		{"site", func(e *Event, _ *Manifest) { e.Scope.Property = Ref{5} }, Unverified},
		{"claim", func(e *Event, _ *Manifest) { e.Supply.Trust = "verified" }, Unverified},
		{"partial", func(e *Event, _ *Manifest) { e.Supply.Chain.Complete = 0 }, Unverified},
		{"missing", func(e *Event, _ *Manifest) { e.Supply = schain.Report{} }, Unverified},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, m := fixture(t)
			tc.edit(&e, &m)
			d := (Shadow{Version: 1, Supply: NewSnapshot(m)}).Evaluate(e, now)
			if d.Supply.State != tc.want || tc.want == Unauthorized && (d.Outcome != Review || len(d.GIVT) != 1) || tc.want == Unverified && d.Outcome != Unknown {
				t.Fatalf("%+v", d)
			}
		})
	}
}

type fakeProvider struct{ measurement Measurement }

func (f fakeProvider) Verify(context.Context, Request) (Measurement, error) {
	return f.measurement, nil
}

func TestVerificationContract(t *testing.T) {
	e := sample()
	req := Request{Scope: e.Scope, EventRef: e.EventRef, MeasurementID: Ref{6}, Format: "web_banner", PolicyVersion: 7, Provider: "synthetic"}
	for _, state := range []State{Measurable, Viewable, NotViewable, Unmeasurable} {
		m := Measurement{Request: req, State: state, ObservedAt: now, Reason: "sample", ExpiresAt: now.Add(time.Minute), Evidence: e.Evidence}
		if state == Unmeasurable {
			m.Reason = "unknown"
		}
		got, err := Verify(t.Context(), fakeProvider{m}, req, now)
		if err != nil || got != m {
			t.Fatal("valid measurement rejected")
		}
		for _, bad := range []func(*Measurement){
			func(x *Measurement) { x.Scope.Tenant = Ref{5} }, func(x *Measurement) { x.EventRef = Ref{5} }, func(x *Measurement) { x.State = "billable" }, func(x *Measurement) { x.Reason = "raw" }, func(x *Measurement) { x.ExpiresAt = now },
		} {
			other := m
			bad(&other)
			if result, err := Verify(t.Context(), fakeProvider{other}, req, now); err == nil || result != (Measurement{}) {
				t.Fatal("unsafe measurement returned")
			}
		}
	}
}

func TestNoPermissionFromMissingContext(t *testing.T) {
	e, m := fixture(t)
	if d := (Shadow{}).Evaluate(e, now); d.Outcome != Unknown || d.Reason != "invalid" {
		t.Fatal("unversioned policy")
	}
	m.ExpiresAt = now.Add(maxAge + time.Second)
	if d := (Shadow{Version: 1, Supply: NewSnapshot(m)}).Evaluate(e, now); d.Outcome != Unknown {
		t.Fatal("unbounded grant")
	}
	if _, err := Verify(t.Context(), fakeProvider{}, Request{}, now); err == nil {
		t.Fatal("empty scope")
	}
}

func TestSnapshotConcurrentRead(t *testing.T) {
	e, m := fixture(t)
	s := Shadow{Version: 1, Supply: NewSnapshot(m)}
	for i := range 16 {
		t.Run("reader", func(t *testing.T) {
			t.Parallel()
			event := e
			expected := Allow
			if i%2 == 1 {
				event.Scope.Tenant = Ref{9}
				expected = Unknown
			}
			if d := s.Evaluate(event, now); d.Outcome != expected {
				t.Fatal("cross-scope result")
			}
		})
	}
}
