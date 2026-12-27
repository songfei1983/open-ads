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
