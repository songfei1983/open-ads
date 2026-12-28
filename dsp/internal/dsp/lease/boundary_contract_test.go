package lease_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
)

func TestReservationReferenceLifetime(t *testing.T) {
	key := randomHex(t, 32)
	if _, err := lease.NewTokenCodec(" ", key); err == nil {
		t.Fatal("accepted empty version")
	}
	codec, err := lease.NewTokenCodec("v1", key)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	claims := lease.ReservationClaims{TenantID: "tenant", ReservationID: "reservation", AuctionID: "auction", BidID: "bid", ImpressionID: "imp", Currency: "USD", ReservedMicros: 5, ExpiresAt: now.Add(time.Minute), Demands: []lease.Demand{{ScopeID: "daily", AmountMicros: 5}}, LeaseIDs: map[string]string{"daily": "lease"}}
	if _, err = codec.Seal(lease.ReservationClaims{}); !errors.Is(err, lease.ErrInvalidReservationToken) {
		t.Fatal(err)
	}
	token, err := codec.Seal(claims)
	if err != nil {
		t.Fatal(err)
	}
	claims.KeyVersion = "v1"
	got, err := codec.Open(token, claims.ExpiresAt.Add(-time.Nanosecond))
	if err != nil || !reflect.DeepEqual(got, claims) {
		t.Fatalf("claims mismatch: %v", err)
	}
	for _, input := range []string{"v2.bad", "v1.bad", token} {
		if _, err = codec.Open(input, claims.ExpiresAt); !errors.Is(err, lease.ErrInvalidReservationToken) {
			t.Fatal("expected rejection", err)
		}
	}
}

func TestContendedScopesAreAtomic(t *testing.T) {
	a := lease.NewAllocator()
	wins := make(chan string, 16)
	var wg sync.WaitGroup
	for i := range 16 {
		scope := fmt.Sprint(i)
		wg.Go(func() {
			if a.Acquire([]string{scope, "shared"}) {
				wins <- scope
			}
		})
	}
	wg.Wait()
	close(wins)
	if len(wins) != 1 {
		t.Fatalf("winners %d", len(wins))
	}
	winner := <-wins
	for i := range 16 {
		scope := fmt.Sprint(i)
		if scope != winner && !a.Acquire([]string{scope}) {
			t.Fatal("partial acquisition", scope)
		}
	}
	for range 2 {
		a.Release([]string{"shared", winner})
	}
	if !a.Acquire([]string{"shared", winner}) {
		t.Fatal("release failed")
	}
}

func TestCancelledBidPreservesBalance(t *testing.T) {
	a := lease.NewBudgetAllocator()
	now := time.Now()
	if err := a.InstallLease("daily", "lease", 10, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	demands := []lease.Demand{{ScopeID: "daily", AmountMicros: 7}}
	if _, err := a.ReserveForBid(ctx, "cancelled", demands, now); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := a.AvailableForBid(ctx, "daily", now); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := a.ReserveForBid(t.Context(), "live", demands, now); err != nil {
		t.Fatal(err)
	}
	if n, err := a.AvailableForBid(t.Context(), "daily", now); err != nil || n != 3 {
		t.Fatal(n, err)
	}
}
