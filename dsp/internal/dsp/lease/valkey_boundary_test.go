package lease

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
)

func TestValkeyBudgetCancellationAndValidation(t *testing.T) {
	a, err := NewValkeyBudgetAllocator(&valkey.Client{}, "tenant", "owner")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	now := time.Now()
	grant := map[string]LeaseGrant{"daily": {ScopeID: "daily", LeaseID: "lease"}}
	daily := Demand{ScopeID: "daily", AmountMicros: maxLuaSafeMicros}
	for _, tc := range []struct {
		name    string
		demands []Demand
		want    error
	}{
		{"exact Lua limit", []Demand{daily}, context.Canceled},
		{"unsafe integer", []Demand{{ScopeID: "daily", AmountMicros: maxLuaSafeMicros + 1}}, ErrInvalidReservation},
		{"duplicate scope", []Demand{daily, daily}, ErrInvalidReservation},
		{"missing second grant", []Demand{daily, {ScopeID: "total", AmountMicros: 1}}, ErrInsufficientBudget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := a.Reserve(ctx, "bid", tc.demands, grant, now.Add(time.Hour))
			if !errors.Is(err, tc.want) || got.ID != "" {
				t.Fatalf("reserve = %+v, %v, want no hold and %v", got, err, tc.want)
			}
		})
	}
	r := Reservation{ID: "bid", Demands: []Demand{daily}, LeaseIDs: map[string]string{"daily": "lease"}}
	if got, err := a.Settle(ctx, r, OutcomeBillable, maxLuaSafeMicros, now); !errors.Is(err, context.Canceled) || got.ID != "" {
		t.Fatalf("canceled settlement = %+v, %v", got, err)
	}
	if _, err := a.Settle(ctx, r, OutcomeLoss, 1, now); !errors.Is(err, ErrInvalidSettlement) {
		t.Fatalf("charged loss = %v", err)
	}
	r.LeaseIDs = nil
	if _, err := a.Settle(ctx, r, OutcomeLoss, 0, now); !errors.Is(err, ErrInvalidSettlement) {
		t.Fatalf("missing lease = %v", err)
	}
}

func TestValkeySettlementErrors(t *testing.T) {
	for _, tc := range []struct {
		reply string
		want  error
	}{
		{"RESERVATION_CONFLICT", ErrReservationConflict},
		{"RESERVATION_NOT_FOUND", ErrInvalidSettlement},
		{"INVALID_LEASE_STATE", ErrInvalidSettlement},
	} {
		got, err := decodeSettlement(nil, errors.New("ERR "+tc.reply))
		if got.ID != "" || !errors.Is(err, tc.want) {
			t.Errorf("%s = %+v, %v, want %v", tc.reply, got, err, tc.want)
		}
	}
	for _, reply := range []any{int64(1), "{", nil} {
		if got, err := decodeSettlement(reply, nil); err == nil || got.ID != "" {
			t.Errorf("malformed reply %v returned %+v, %v", reply, got, err)
		}
	}
}

func TestReservationProtocolRejectsMismatchedReplay(t *testing.T) {
	var fingerprint [32]byte
	for _, tc := range []struct {
		reply string
		want  error
	}{
		{"BID_DEADLINE_EXCEEDED", context.DeadlineExceeded},
		{"RESERVATION_CONFLICT", ErrReservationConflict},
		{"INSUFFICIENT_BUDGET", ErrInsufficientBudget},
	} {
		if got, err := decodeReservation(nil, errors.New(tc.reply), fingerprint); got.ID != "" || !errors.Is(err, tc.want) {
			t.Fatalf("%+v %v", got, err)
		}
	}
	for _, bad := range []any{int64(1), "{", nil} {
		if got, err := decodeReservation(bad, nil, fingerprint); err == nil || got.ID != "" {
			t.Fatalf("%+v %v", got, err)
		}
	}
	const stored = `{"fingerprint":"0000000000000000000000000000000000000000000000000000000000000000","reservation":{"id":"bid","demands":[{"scope_id":"daily","amount_micros":9007199254740991}]}}`
	got, err := decodeReservation(stored, nil, fingerprint)
	if err != nil || got.ID != "bid" || len(got.Demands) != 1 || got.Demands[0].AmountMicros != 9007199254740991 {
		t.Fatalf("%+v %v", got, err)
	}
	fingerprint[0] = 1
	if got, err := decodeReservation(stored, nil, fingerprint); got.ID != "" || !errors.Is(err, ErrReservationConflict) {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestRuntimeGrantFailureKeepsPreviousView(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	a, err := NewValkeyBudgetAllocator(&valkey.Client{}, "tenant", "owner")
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewValkeyReserver(a, time.Minute, time.Hour, time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	g := LeaseGrant{ScopeID: dailyScope, LeaseID: contractDaily, Available: maxLuaSafeMicros, ExpiresAt: now.Add(time.Minute), RetainUntil: now.Add(time.Hour)}
	grants := []LeaseGrant{g, g}
	grants[1].ScopeID = totalScope
	grants[1].LeaseID = contractTotal
	r.grants[dailyScope] = LeaseGrant{ScopeID: dailyScope, LeaseID: "old", ExpiresAt: now}
	for _, create := range []bool{true, false} {
		if err := r.InstallRuntimeGrants(ctx, grants, []bool{create, create}); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	if err := r.RefreshRuntimeGrants(ctx, grants); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if len(r.grants) != 1 || r.grants[dailyScope].LeaseID != "old" {
		t.Fatalf("%v", r.grants)
	}
	if n, err := r.AvailableForBid(t.Context(), dailyScope, now); n != 0 || err != nil {
		t.Fatalf("%d %v", n, err)
	}
	if err := r.InstallRuntimeGrants(ctx, grants, nil); !errors.Is(err, ErrInvalidLease) {
		t.Fatal(err)
	}
	if err := r.RefreshRuntimeGrants(ctx, grants[:1]); !errors.Is(err, ErrInvalidLease) {
		t.Fatal(err)
	}
	g.Available++
	if err := a.InstallRuntime(ctx, g, true); !errors.Is(err, ErrInvalidLease) {
		t.Fatal(err)
	}
}
