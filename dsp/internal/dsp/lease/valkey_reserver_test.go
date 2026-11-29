package lease

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestBidBudgetOperationsHonorExpiredRequest(t *testing.T) {
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	reserver := &ValkeyReserver{}
	now := time.Now()
	if _, err := reserver.AvailableForBid(ctx, "daily", now); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("AvailableForBid error = %v", err)
	}
	if _, err := reserver.ReserveForBid(ctx, "bid", []Demand{{ScopeID: "daily", AmountMicros: 1}}, now); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ReserveForBid error = %v", err)
	}
}

func TestReserveReadsGrantsWhileSupervisorUpdates(t *testing.T) {
	reserver := &ValkeyReserver{
		allocator:     &ValkeyBudgetAllocator{},
		operationTTL:  time.Second,
		settlementTTL: time.Minute,
		grants:        make(map[string]LeaseGrant),
	}
	start := make(chan struct{})
	var supervisor sync.WaitGroup
	supervisor.Go(func() {
		<-start
		for range 1_000 {
			reserver.mu.Lock()
			reserver.grants["daily"] = LeaseGrant{ScopeID: "daily", ExpiresAt: time.Now().Add(time.Minute)}
			reserver.mu.Unlock()
		}
	})
	close(start)
	defer supervisor.Wait()
	for range 1_000 {
		// An empty ID reaches allocator validation without any Valkey I/O.
		_, err := reserver.ReserveForBid(t.Context(), "", []Demand{{ScopeID: "daily", AmountMicros: 1}}, time.Now())
		if !errors.Is(err, ErrInvalidReservation) {
			t.Fatalf("Reserve() error = %v, want ErrInvalidReservation", err)
		}
	}
}
