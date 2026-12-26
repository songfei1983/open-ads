package lease_test

import (
	"context"
	"database/sql"
	"encoding/hex"
	"sync"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
)

func TestReclaimDoesNotLockLiveLeases(t *testing.T) {
	db := newIntegrationDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tenant, line := randomHex(t, 16), randomHex(t, 16)
	seedLineItem(t, ctx, db, tenant, randomHex(t, 16), randomHex(t, 16), line, "USD")
	store, err := lease.NewSQLBudgetStore(db, hex.EncodeToString(tenant))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, scope := range []string{"daily", "lifetime"} {
		if err := store.EnsureAccount(ctx, hex.EncodeToString(line), scope, now, "USD", 1000); err != nil {
			t.Fatal(err)
		}
	}
	grants, err := store.AllocateRuntimeGrants(ctx, hex.EncodeToString(line), "live", "live", 100, now)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer rollbackTestTx(t, lock)
	var held int64
	if err := lock.QueryRowContext(ctx, "SELECT held_micros FROM budget_lease WHERE tenant_id=? AND lease_id=UNHEX(?) FOR UPDATE", tenant, grants[0].LeaseID).Scan(&held); err != nil {
		t.Fatal(err)
	}
	deadline, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	reclaimed, err := store.ReclaimExpiredLeases(deadline, now)
	if err != nil || reclaimed != 0 {
		t.Fatalf("reclaimer blocked or modified a live lease: count=%d err=%v", reclaimed, err)
	}
}

func TestConcurrentReclaimReturnsEachExpiredRiskOnce(t *testing.T) {
	db := newIntegrationDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tenant, line := randomHex(t, 16), randomHex(t, 16)
	seedLineItem(t, ctx, db, tenant, randomHex(t, 16), randomHex(t, 16), line, "USD")
	store, err := lease.NewSQLBudgetStore(db, hex.EncodeToString(tenant))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, scope := range []string{"daily", "lifetime"} {
		if err := store.EnsureAccount(ctx, hex.EncodeToString(line), scope, now, "USD", 1000); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.AllocateRuntimeGrants(ctx, hex.EncodeToString(line), "old", "old", 100, now); err != nil {
		t.Fatal(err)
	}
	var workers sync.WaitGroup
	counts := make(chan int, 2)
	for range 2 {
		workers.Go(func() {
			count, err := store.ReclaimExpiredLeases(ctx, now.Add(16*time.Minute))
			if err != nil {
				t.Error(err)
			}
			counts <- count
		})
	}
	workers.Wait()
	close(counts)
	total := 0
	for count := range counts {
		total += count
	}
	if total != 2 {
		t.Fatalf("released %d leases, want exactly 2", total)
	}
	var remaining int64
	if err := db.QueryRowContext(ctx, "SELECT SUM(leased_micros) FROM budget_account WHERE tenant_id=?", tenant).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("remaining risk %d: %v", remaining, err)
	}
}
