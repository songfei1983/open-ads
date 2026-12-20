package lease

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSettlementLimiterIsolationAndCancellation(t *testing.T) {
	var l settlementLimiter
	take := func(id string) func() {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		release, err := l.acquire(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return release
	}
	first, second := take("a"), take("a")
	take("b")()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := l.acquire(ctx, "a"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked acquire: %v", err)
	}
	first()
	take("a")()
	second()
	if len(l.active) != 0 {
		t.Fatal("retained idle lease")
	}
}

func TestSettlementLimiterConcurrentReuse(t *testing.T) {
	var l settlementLimiter
	var active atomic.Int32
	var wg sync.WaitGroup
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for range 100 {
		wg.Go(func() {
			release, err := l.acquire(ctx, "shared")
			if err != nil {
				t.Error(err)
				return
			}
			defer release()
			if active.Add(1) > concurrentSettlementsPerLease {
				t.Error("exceeded limit")
			}
			active.Add(-1)
		})
	}
	wg.Wait()
	if len(l.active) != 0 {
		t.Fatal("leaked queue")
	}
}
