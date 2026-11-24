package lease

import (
	"errors"
	"sync"
	"testing"
	"time"
)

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
			reserver.grants["daily"] = LeaseGrant{ScopeID: "daily"}
			reserver.mu.Unlock()
		}
	})
	close(start)
	defer supervisor.Wait()
	for range 1_000 {
		// An empty ID reaches allocator validation without any Valkey I/O.
		_, err := reserver.Reserve("", []Demand{{ScopeID: "daily", AmountMicros: 1}}, time.Now())
		if !errors.Is(err, ErrInvalidReservation) {
			t.Fatalf("Reserve() error = %v, want ErrInvalidReservation", err)
		}
	}
}
