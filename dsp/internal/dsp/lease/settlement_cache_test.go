package lease

import (
	"context"
	"errors"
	"slices"
	"testing"
)

type receiptCacheFunc func(context.Context, ...string) (any, error)

func (f receiptCacheFunc) Do(ctx context.Context, args ...string) (any, error) {
	return f(ctx, args...)
}

func TestSettlementReceiptCache(t *testing.T) {
	unavailable := errors.New("cache unavailable")
	for _, tc := range []struct {
		name     string
		cached   any
		cacheErr error
		dbErr    error
		wantOps  []string
	}{
		{name: "confirmed replay skips database", cached: "billable:4200", wantOps: []string{"GET"}},
		{name: "cold receipt persisted before caching", wantOps: []string{"GET", "database", "SET"}},
		{name: "cache outage falls back", cacheErr: unavailable, wantOps: []string{"GET", "database", "SET"}},
		{name: "different amount preserves conflict handling", cached: "billable:4199", dbErr: ErrReservationConflict, wantOps: []string{"GET", "database"}},
		{name: "different outcome preserves conflict handling", cached: "loss:0", dbErr: ErrReservationConflict, wantOps: []string{"GET", "database"}},
		{name: "database failure leaves cache cold", dbErr: ErrSettlementExpired, wantOps: []string{"GET", "database"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ops []string
			cache := settlementCache{prefix: "receipt:", client: receiptCacheFunc(func(ctx context.Context, args ...string) (any, error) {
				ops = append(ops, args[0])
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("cache operation has no deadline")
				}
				if args[1] != "receipt:00ff" {
					t.Fatalf("unexpected cache key %q", args[1])
				}
				if args[0] == "SET" && !slices.Equal(args[2:], []string{"billable:4200", "EX", "60"}) {
					t.Fatalf("unexpected receipt %v", args[2:])
				}
				return tc.cached, tc.cacheErr
			})}
			params := SettlementParams{Outcome: OutcomeBillable, ActualAmount: 4200}
			err := cache.settle(t.Context(), params, []byte{0, 255}, func(context.Context, SettlementParams, []byte) error {
				ops = append(ops, "database")
				return tc.dbErr
			})
			if !errors.Is(err, tc.dbErr) || !slices.Equal(ops, tc.wantOps) {
				t.Fatalf("got %v with %v, want %v with %v", err, ops, tc.dbErr, tc.wantOps)
			}
		})
	}
}
