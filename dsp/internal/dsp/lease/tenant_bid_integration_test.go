//go:build budgetprobe

package lease_test

import (
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
)

// Deliberately collide the line, grant request, owner, reservation and loss event IDs.
func TestTenantBidHolds(t *testing.T) {
	addr := os.Getenv("PAUSED_ADDR")
	if !strings.HasPrefix(addr, "127.0.0.1:") || !strings.Contains(os.Getenv("DSP_MARIADB_TEST_DSN"), "@tcp(127.0.0.1:") {
		t.Fatal("isolated loopback resources required")
	}
	db := newIntegrationDB(t)
	ctx := t.Context()
	client := &valkey.Client{Address: addr, Password: os.Getenv("RBAC_LIVE_PASSWORD"), Timeout: time.Second}
	defer closeTestResource(t, client)
	advertiser, campaign, line := randomHex(t, 16), randomHex(t, 16), randomHex(t, 16)
	lineID := hex.EncodeToString(line)
	now := time.Now().UTC()
	var tenants [2]string
	var grantsByTenant [2][]lease.LeaseGrant
	var stores [2]*lease.SQLBudgetStore
	var holds [2]*lease.ValkeyReserver
	for i := range tenants {
		tenant := randomHex(t, 16)
		seedLineItem(t, ctx, db, tenant, advertiser, campaign, line, "USD")
		id := hex.EncodeToString(tenant)
		tenants[i] = id
		store, err := lease.NewSQLBudgetStore(db, id)
		if err != nil {
			t.Fatal(err)
		}
		stores[i] = store
		for _, scope := range []string{"daily", "lifetime"} {
			if err := store.EnsureAccount(ctx, lineID, scope, now, "USD", 100); err != nil {
				t.Fatal(err)
			}
		}
		grants, err := store.AllocateRuntimeGrants(ctx, lineID, "owner", "request", 80, now)
		if err != nil {
			t.Fatal(err)
		}
		allocator, err := lease.NewValkeyBudgetAllocator(client, id, "owner")
		if err != nil {
			t.Fatal(err)
		}
		holds[i], err = lease.NewValkeyReserver(allocator, time.Minute, 11*time.Minute, time.Second, nil)
		if err != nil {
			t.Fatal(err)
		}
		grantsByTenant[i] = grants
		installAndConsumeGrants(t, ctx, store, holds[i], grants, now)
	}
	check := func(want [2]string) {
		t.Helper()
		for i, r := range holds {
			checkBidHold(t, client, i, tenants[i], lineID, r, grantsByTenant[i], now, want[i])
		}
	}
	check([2]string{"60", "60"})
	settleOnReplica(t, ctx, client, stores[0], tenants[0], now)
	check([2]string{"0", "60"})
	settleOnReplica(t, ctx, client, stores[1], tenants[1], now)
	check([2]string{"0", "0"})
}

func checkBidHold(t *testing.T, client *valkey.Client, i int, tenant, lineID string, r *lease.ValkeyReserver, grants []lease.LeaseGrant, now time.Time, want string) {
	t.Helper()
	for _, g := range grants {
		held, err := client.Do(t.Context(), "HGET", "dsp:budget:runtime:{"+tenant+"}:"+g.LeaseID, "held_micros")
		if err != nil || held != want {
			t.Fatalf("tenant %d held=%v want=%s err=%v", i, held, want, err)
		}
	}
	for _, scope := range []string{":daily", ":lifetime"} {
		got, err := r.AvailableForBid(t.Context(), lineID+scope, now)
		if err != nil || got != 20 {
			t.Fatalf("tenant %d %s available=%v want=20 err=%v", i, scope, got, err)
		}
	}
}
