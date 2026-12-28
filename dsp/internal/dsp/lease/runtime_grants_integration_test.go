package lease_test

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/observability"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
)

func TestRuntimeGrantsAccountForAllRisk(t *testing.T) {
	db := newIntegrationDB(t)
	ctx := t.Context()
	tenant, lineItem := randomHex(t, 16), randomHex(t, 16)
	seedLineItem(t, ctx, db, tenant, randomHex(t, 16), randomHex(t, 16), lineItem, "USD")
	tenantID, lineID := hex.EncodeToString(tenant), hex.EncodeToString(lineItem)
	store, err := lease.NewSQLBudgetStore(db, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, scope := range []string{"daily", "lifetime"} {
		if err := store.EnsureAccount(ctx, lineID, scope, now, "USD", 100); err != nil {
			t.Fatal(err)
		}
	}
	grants := allocateCompetingGrants(t, ctx, store, lineID, now)
	if t.Failed() {
		return
	}
	// One reservation settles while both grants still have other risk.
	demands := []lease.Demand{}
	ids := map[string]string{}
	for _, grant := range grants[0] {
		demands = append(demands, lease.Demand{ScopeID: grant.ScopeID, AmountMicros: 10})
		ids[grant.ScopeID] = grant.LeaseID
	}
	params := lease.SettlementParams{TenantID: tenantID, ReservationID: randomUUIDString(t),
		Outcome: lease.OutcomeBillable, ActualAmount: 7, Currency: "USD",
		SourceEventKey: randomUUIDString(t), EventID: randomUUIDString(t), AuctionID: "runtime-grant",
		BidID: "runtime-grant-bid", ImpID: "1", Demands: demands, LeaseIDs: ids}
	for range 2 {
		if err := store.SettleReservation(ctx, params); err != nil {
			t.Fatal(err)
		}
	}
	assertGrantBalances(t, ctx, store, db, tenant, now)
}

func TestRuntimeInstallNeverRefillsLostOrConsumedGrant(t *testing.T) {
	db := newIntegrationDB(t)
	address := os.Getenv("DSP_VALKEY_TEST_ADDR")
	if address == "" {
		t.Skip("DSP_VALKEY_TEST_ADDR is not set")
	}
	ctx := t.Context()
	tenant, lineItem := randomHex(t, 16), randomHex(t, 16)
	seedLineItem(t, ctx, db, tenant, randomHex(t, 16), randomHex(t, 16), lineItem, "USD")
	tenantID, lineID := hex.EncodeToString(tenant), hex.EncodeToString(lineItem)
	store, err := lease.NewSQLBudgetStore(db, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, scope := range []string{"daily", "lifetime"} {
		if err := store.EnsureAccount(ctx, lineID, scope, now, "USD", 100); err != nil {
			t.Fatal(err)
		}
	}
	grants, err := store.AllocateRuntimeGrants(ctx, lineID, "owner", "request", 80, now)
	if err != nil {
		t.Fatal(err)
	}
	client := &valkey.Client{Address: address, Username: os.Getenv("DSP_VALKEY_TEST_USER"), Password: os.Getenv("DSP_VALKEY_TEST_PASSWORD")}
	defer closeTestResource(t, client)
	allocator, err := lease.NewValkeyBudgetAllocator(client, tenantID, "owner")
	if err != nil {
		t.Fatal(err)
	}
	reserver, err := lease.NewValkeyReserver(allocator, time.Minute, 11*time.Minute, time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	allow, demands := installAndConsumeGrants(t, ctx, store, reserver, grants, now)
	settleOnReplica(t, ctx, client, store, tenantID, now)
	renewed := renewConsumedGrants(t, ctx, store, reserver, grants, now)
	assertLostGrantsRejected(t, ctx, client, reserver, tenantID, grants, renewed, allow, demands, now)
}

func TestRuntimeGrantRetryRetainsOriginalBudgetPeriod(t *testing.T) {
	db := newIntegrationDB(t)
	ctx := t.Context()
	tenant, lineItem := randomHex(t, 16), randomHex(t, 16)
	seedLineItem(t, ctx, db, tenant, randomHex(t, 16), randomHex(t, 16), lineItem, "USD")
	store, err := lease.NewSQLBudgetStore(db, hex.EncodeToString(tenant))
	if err != nil {
		t.Fatal(err)
	}
	lineID := hex.EncodeToString(lineItem)
	day := time.Now().UTC().Truncate(24 * time.Hour)
	now := day.Add(24*time.Hour - time.Second)
	for _, scope := range []string{"daily", "lifetime"} {
		if err := store.EnsureAccount(ctx, lineID, scope, now, "USD", 100); err != nil {
			t.Fatal(err)
		}
	}
	grants, err := store.AllocateRuntimeGrants(ctx, lineID, "owner", "midnight", 80, now)
	if err != nil {
		t.Fatal(err)
	}
	if !grants[0].ExpiresAt.Equal(day.Add(24 * time.Hour)) {
		t.Fatal("grant issues bids into the next day")
	}
	repeated, err := store.AllocateRuntimeGrants(ctx, lineID, "owner", "midnight", 80, now.Add(2*time.Second))
	if err != nil || !repeated[0].PeriodStart.Equal(day) {
		t.Fatalf("commit retry lost old period: %v", err)
	}
	if _, err := store.RenewRuntimeGrants(ctx, grants, "owner", now.Add(2*time.Second)); err == nil {
		t.Fatal("yesterday's grant renewed into a new budget day")
	}
	// Legacy projections contain no budget limit fields. Roll the new day
	// from the last durable daily policy without overwriting that policy.
	if _, err := db.ExecContext(ctx, `INSERT INTO dsp_published_config
		(tenant_id, aggregate_type, aggregate_id, aggregate_version, config_version, payload, updated_at)
		VALUES (?, 'line_item', ?, 1, 1, '{"Active":true,"Currency":"USD"}', NOW(6))`, tenant, lineItem); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.ExecContext(context.WithoutCancel(ctx), "DELETE FROM dsp_published_config WHERE tenant_id = ?", tenant); err != nil {
			t.Error(err)
		}
	})
	next, err := store.AllocateRuntimeGrants(ctx, lineID, "owner", "next-day", 80, now.Add(2*time.Second))
	if err != nil || !next[0].PeriodStart.Equal(day.Add(24*time.Hour)) || next[0].Available != 20 {
		t.Fatalf("new day lost original lifetime risk or legacy policy: grants=%v error=%v", next, err)
	}
}

func TestPacedGrantsShareOneDailyLimit(t *testing.T) {
	db := newIntegrationDB(t)
	ctx := t.Context()
	tenant, line := randomHex(t, 16), randomHex(t, 16)
	seedLineItem(t, ctx, db, tenant, randomHex(t, 16), randomHex(t, 16), line, "USD")
	store, err := lease.NewSQLBudgetStore(db, hex.EncodeToString(tenant))
	if err != nil {
		t.Fatal(err)
	}
	id := hex.EncodeToString(line)
	day := time.Now().UTC().Truncate(24 * time.Hour)
	for _, scope := range []string{"daily", "lifetime"} {
		if err := store.EnsureAccount(ctx, id, scope, day, "USD", 2400); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for _, owner := range []string{"one", "two"} {
		wg.Go(func() {
			grants, err := store.AllocatePacedRuntimeGrants(ctx, id, owner, owner, 80, day)
			if err != nil || len(grants) != 2 || grants[0].Available != grants[1].Available {
				t.Errorf("pair: %v %v", grants, err)
			}
		})
	}
	wg.Wait()
	if _, err := store.AllocatePacedRuntimeGrants(ctx, id, "third", "third", 100, day.Add(59*time.Minute)); !errors.Is(err, lease.ErrInsufficientBudget) {
		t.Fatalf("hourly ceiling: %v", err)
	}
	next, err := store.AllocatePacedRuntimeGrants(ctx, id, "third", "third", 200, day.Add(time.Hour))
	if err != nil || next[0].Available != 100 {
		t.Fatalf("second hour: %v %v", next, err)
	}
	last, err := store.AllocatePacedRuntimeGrants(ctx, id, "end", "end", 2400, day.Add(23*time.Hour))
	if err != nil || last[0].Available != 2200 {
		t.Fatalf("carry: %v %v", last, err)
	}
}

func TestBillableEventCollisionAcrossStores(t *testing.T) {
	for _, sameSource := range []bool{false, true} {
		name := "different source"
		if sameSource {
			name = "same source"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			db := newIntegrationDB(t)
			tenant, item := randomHex(t, 16), randomHex(t, 16)
			seedLineItem(t, ctx, db, tenant, randomHex(t, 16), randomHex(t, 16), item, "USD")
			id, line := hex.EncodeToString(tenant), hex.EncodeToString(item)
			a, err := lease.NewSQLBudgetStore(db, id)
			if err != nil {
				t.Fatal(err)
			}
			b, err := lease.NewSQLBudgetStore(db, id)
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			for _, scope := range []string{"daily", "lifetime"} {
				if err := a.EnsureAccount(ctx, line, scope, now, "USD", 1000); err != nil {
					t.Fatal(err)
				}
			}
			grants, err := a.AllocateRuntimeGrants(ctx, line, "owner", "collision", 20, now)
			if err != nil {
				t.Fatal(err)
			}
			batch, _ := dualScopeBatch(t, id, grants, 2)
			batch[1].Outcome, batch[1].ActualAmount = lease.OutcomeBillable, 7
			batch[1].EventID = batch[0].EventID
			if sameSource {
				batch[1].SourceEventKey = batch[0].SourceEventKey
			}
			winner := raceBillableEvent(t, ctx, a, b, batch)
			if err := b.SettleReservation(ctx, batch[winner]); err != nil {
				t.Fatalf("winning replay: %v", err)
			}
			if err := a.SettleReservation(ctx, batch[1-winner]); !errors.Is(err, lease.ErrReservationConflict) {
				t.Fatalf("losing retry: %v", err)
			}
			assertSingleBillableEvent(t, ctx, db, tenant, batch[winner])
		})
	}
}

func raceBillableEvent(t *testing.T, ctx context.Context, a, b *lease.SQLBudgetStore, batch []lease.SettlementParams) int {
	t.Helper()
	start := make(chan struct{})
	var wg sync.WaitGroup
	var results [2]error
	for i, store := range []*lease.SQLBudgetStore{a, b} {
		wg.Go(func() {
			<-start
			results[i] = store.SettleReservation(ctx, batch[i])
		})
	}
	close(start)
	wg.Wait()
	for i, err := range results {
		if err == nil && errors.Is(results[1-i], lease.ErrReservationConflict) {
			return i
		}
	}
	t.Fatalf("want one success and one reservation conflict, got %v", results)
	return -1
}

func assertSingleBillableEvent(t *testing.T, ctx context.Context, db *sql.DB, tenant []byte, winner lease.SettlementParams) {
	t.Helper()
	var accounts, holds, receipts, events, entries int
	err := db.QueryRowContext(ctx, `SELECT
 (SELECT COUNT(*) FROM budget_account WHERE tenant_id=? AND leased_micros=10 AND spent_micros=7),
 (SELECT COUNT(*) FROM budget_lease WHERE tenant_id=? AND held_micros=10 AND status='active'),
 (SELECT COUNT(*) FROM budget_reservation_settlement WHERE tenant_id=?),
 (SELECT COUNT(*) FROM dsp_delivery_event WHERE tenant_id=? AND bid_id=?),
 (SELECT COUNT(*) FROM advertiser_spend_ledger WHERE tenant_id=?)`,
		tenant, tenant, tenant, tenant, winner.BidID, tenant).Scan(&accounts, &holds, &receipts, &events, &entries)
	if err != nil {
		t.Fatal(err)
	}
	if accounts != 2 || holds != 2 || receipts != 2 || events != 1 || entries != 1 {
		t.Fatalf("accounts=%d holds=%d receipts=%d events=%d entries=%d", accounts, holds, receipts, events, entries)
	}
}

func TestRuntimeDualScopeBatchAndRollback(t *testing.T) {
	db := newIntegrationDB(t)
	ctx := t.Context()
	tenant, item := randomHex(t, 16), randomHex(t, 16)
	seedLineItem(t, ctx, db, tenant, randomHex(t, 16), randomHex(t, 16), item, "USD")
	id, line := hex.EncodeToString(tenant), hex.EncodeToString(item)
	store, err := lease.NewSQLBudgetStore(db, id)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	const count = 64
	for _, scope := range []string{"daily", "lifetime"} {
		if err := store.EnsureAccount(ctx, line, scope, now, "USD", 1000); err != nil {
			t.Fatal(err)
		}
	}
	grants, err := store.AllocateRuntimeGrants(ctx, line, "owner", "batch", count*10, now)
	if err != nil || len(grants) != 2 {
		t.Fatalf("allocate: %v", err)
	}
	batch, ids := dualScopeBatch(t, id, grants, count)
	checkDualScopeRollback(t, ctx, db, store, line, ids, batch)
	db.SetMaxOpenConns(16)
	done := make(chan error, count)
	start := time.Now()
	for _, p := range batch {
		go func() { done <- store.SettleReservation(ctx, p) }()
	}
	for range count {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	t.Logf("dual scope batch %d us", time.Since(start).Microseconds())
	var accounts, settled, receipts, spend int
	err = db.QueryRowContext(ctx, `SELECT
 (SELECT COUNT(*) FROM budget_account WHERE tenant_id=? AND leased_micros=0 AND spent_micros=?),
 (SELECT COUNT(*) FROM budget_lease WHERE tenant_id=? AND held_micros=0 AND status='settled'),
 (SELECT COUNT(*) FROM budget_reservation_settlement WHERE tenant_id=?),
 (SELECT SUM(amount_micros) FROM advertiser_spend_ledger WHERE tenant_id=?)`, tenant, count/2*7, tenant, tenant, tenant).Scan(&accounts, &settled, &receipts, &spend)
	if err != nil || accounts != 2 || settled != 2 || receipts != count*2 || spend != count/2*7 {
		t.Fatalf("accounts=%d settled=%d receipts=%d spend=%d err=%v", accounts, settled, receipts, spend, err)
	}
}

func allocateCompetingGrants(t *testing.T, ctx context.Context, store *lease.SQLBudgetStore, lineID string, now time.Time) [2][]lease.LeaseGrant {
	t.Helper()
	var grants [2][]lease.LeaseGrant
	var workers sync.WaitGroup
	for i := range grants {
		workers.Go(func() {
			owner := []string{"one", "two"}[i]
			var err error
			grants[i], err = store.AllocateRuntimeGrants(ctx, lineID, owner, owner, 80, now)
			if err != nil {
				t.Error(err)
			}
		})
	}
	workers.Wait()
	if t.Failed() {
		return grants
	}
	if len(grants[0]) != 2 || len(grants[1]) != 2 ||
		grants[0][0].Available+grants[1][0].Available != 100 {
		t.Fatalf("grants exceed or omit risk: %+v", grants)
	}
	repeated, err := store.AllocateRuntimeGrants(ctx, lineID, "one", "one", 80, now)
	if err != nil || repeated[0].LeaseID != grants[0][0].LeaseID {
		t.Fatalf("uncertain commit repeat changed grant: %v", err)
	}
	if _, err := store.AllocateRuntimeGrants(ctx, lineID, "restart", "new", 80, now); !errors.Is(err, lease.ErrInsufficientBudget) {
		t.Fatalf("new incarnation copied existing leased risk: %v", err)
	}
	if err := store.EnsureAccount(ctx, lineID, "daily", now, "USD", 50); err == nil {
		t.Fatal("budget reduction below already granted risk was accepted")
	}
	return grants
}

func assertGrantBalances(t *testing.T, ctx context.Context, store *lease.SQLBudgetStore, db *sql.DB, tenant []byte, now time.Time) {
	t.Helper()
	var active, quarantine int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM budget_lease
		WHERE tenant_id = ? AND runtime_managed AND status = 'active'`, tenant).Scan(&active); err != nil {
		t.Fatal(err)
	}
	if active != 4 {
		t.Fatalf("partial settlement closed shared grants: active=%d", active)
	}
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM dsp_notice_quarantine WHERE tenant_id = ?", tenant).Scan(&quarantine); err != nil {
		t.Fatal(err)
	}
	if quarantine != 0 {
		t.Fatalf("normal grants caused %d quarantine entries", quarantine)
	}
	reclaimed, err := store.ReclaimExpiredLeases(ctx, now.Add(16*time.Minute))
	if err != nil || reclaimed != 4 {
		t.Fatalf("reclaim=%d, %v", reclaimed, err)
	}
	reclaimed, err = store.ReclaimExpiredLeases(ctx, now.Add(17*time.Minute))
	if err != nil || reclaimed != 0 {
		t.Fatalf("duplicate reclaim=%d, %v", reclaimed, err)
	}
	var leased, spent int64
	if err := db.QueryRowContext(ctx, "SELECT SUM(leased_micros), SUM(spent_micros) FROM budget_account WHERE tenant_id = ?", tenant).Scan(&leased, &spent); err != nil {
		t.Fatal(err)
	}
	if leased != 0 || spent != 14 {
		t.Fatalf("after reclaim leased=%d spent across two scopes=%d", leased, spent)
	}
}

func installAndConsumeGrants(t *testing.T, ctx context.Context, store *lease.SQLBudgetStore, reserver *lease.ValkeyReserver, grants []lease.LeaseGrant, now time.Time) ([]bool, []lease.Demand) {
	t.Helper()
	var err error
	allow := make([]bool, 2)
	for i, grant := range grants {
		allow[i], err = store.ClaimRuntimeInstall(ctx, grant.LeaseID)
		if err != nil || !allow[i] {
			t.Fatalf("first installation permission=%v, %v", allow[i], err)
		}
	}
	if err := reserver.InstallRuntimeGrants(ctx, grants, allow); err != nil {
		t.Fatal(err)
	}
	demands := make([]lease.Demand, 0, len(grants))
	for _, grant := range grants {
		demands = append(demands, lease.Demand{ScopeID: grant.ScopeID, AmountMicros: 60})
	}
	if _, err := reserver.ReserveForBid(ctx, "first", demands, now); err != nil {
		t.Fatal(err)
	}
	for i, grant := range grants {
		allow[i], err = store.ClaimRuntimeInstall(ctx, grant.LeaseID)
		if err != nil || allow[i] {
			t.Fatalf("repeat installation permission=%v, %v", allow[i], err)
		}
	}
	if err := reserver.InstallRuntimeGrants(ctx, grants, allow); err != nil {
		t.Fatal(err)
	}
	if _, err := reserver.ReserveForBid(ctx, "second", demands, now); !errors.Is(err, lease.ErrInsufficientBudget) {
		t.Fatalf("reinstallation refilled consumed risk: %v", err)
	}
	return allow, demands
}

func settleOnReplica(t *testing.T, ctx context.Context, client *valkey.Client, store *lease.SQLBudgetStore, tenantID string, now time.Time) {
	t.Helper()
	other, err := lease.NewValkeyBudgetAllocator(client, tenantID, "receiving-replica")
	if err != nil {
		t.Fatal(err)
	}
	reservation, err := other.LoadReservation(ctx, "first")
	if err != nil {
		t.Fatal(err)
	}
	params := lease.SettlementParams{TenantID: tenantID, ReservationID: "first",
		Outcome: lease.OutcomeLoss, Currency: "USD", SourceEventKey: "cross-instance-loss",
		Demands: reservation.Demands, LeaseIDs: reservation.LeaseIDs}
	if err := store.SettleReservation(ctx, params); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Settle(ctx, reservation, lease.OutcomeLoss, 0, now); err != nil {
		t.Fatalf("another replica could not settle the original grant: %v", err)
	}
}

func renewConsumedGrants(t *testing.T, ctx context.Context, store *lease.SQLBudgetStore, reserver *lease.ValkeyReserver, grants []lease.LeaseGrant, now time.Time) []lease.LeaseGrant {
	t.Helper()
	renewed, err := store.RenewRuntimeGrants(ctx, grants, "owner", now.Add(5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if err := reserver.RefreshRuntimeGrants(ctx, renewed); err != nil {
		t.Fatal(err)
	}
	for _, grant := range renewed {
		available, err := reserver.AvailableForBid(ctx, grant.ScopeID, time.Now())
		if err != nil || available != 20 {
			t.Fatalf("renewal changed available balance: %d, %v", available, err)
		}
	}
	return renewed
}

func assertLostGrantsRejected(t *testing.T, ctx context.Context, client *valkey.Client, reserver *lease.ValkeyReserver, tenantID string, grants, renewed []lease.LeaseGrant, allow []bool, demands []lease.Demand, now time.Time) {
	t.Helper()
	// A restored snapshot contains the prior server generation even when the
	// key and its balance are present. The reserve script must reject it.
	key := "dsp:budget:runtime:{" + tenantID + "}:" + grants[0].LeaseID
	if _, err := client.Do(ctx, "HSET", key, "server_run_id", "previous-generation"); err != nil {
		t.Fatal(err)
	}
	small := []lease.Demand{{ScopeID: grants[0].ScopeID, AmountMicros: 1}, {ScopeID: grants[1].ScopeID, AmountMicros: 1}}
	if _, err := reserver.ReserveForBid(ctx, "after-restore", small, time.Now()); err == nil {
		t.Fatal("old-generation runtime balance allowed new risk")
	}
	if err := reserver.RefreshRuntimeGrants(ctx, renewed); err == nil {
		t.Fatal("old-generation state was renewed")
	}
	for _, grant := range grants {
		key := "dsp:budget:runtime:{" + tenantID + "}:" + grant.LeaseID
		if _, err := client.Do(ctx, "DEL", key); err != nil {
			t.Fatal(err)
		}
	}
	if err := reserver.InstallRuntimeGrants(ctx, grants, allow); err == nil {
		t.Fatal("lost Valkey state was refilled")
	}
	if _, err := reserver.ReserveForBid(ctx, "after-loss", demands, now); err == nil {
		t.Fatal("missing Valkey state allowed a reservation")
	}
}

func dualScopeBatch(t *testing.T, id string, grants []lease.LeaseGrant, count int) ([]lease.SettlementParams, map[string]string) {
	t.Helper()
	ids := map[string]string{}
	demands := make([]lease.Demand, 0, len(grants))
	for _, g := range grants {
		ids[g.ScopeID] = g.LeaseID
		demands = append(demands, lease.Demand{ScopeID: g.ScopeID, AmountMicros: 10})
	}
	batch := make([]lease.SettlementParams, count)
	for i := range batch {
		p := lease.SettlementParams{TenantID: id, ReservationID: randomUUIDString(t), Outcome: lease.OutcomeLoss, Currency: "USD",
			SourceEventKey: randomUUIDString(t), EventID: randomUUIDString(t), AuctionID: randomUUIDString(t), BidID: randomUUIDString(t), ImpID: "1", Demands: demands, LeaseIDs: ids}
		if i%2 == 0 {
			p.Outcome, p.ActualAmount = lease.OutcomeBillable, 7
		}
		batch[i] = p
	}
	return batch, ids
}

func checkDualScopeRollback(t *testing.T, ctx context.Context, db *sql.DB, store *lease.SQLBudgetStore, line string, ids map[string]string, batch []lease.SettlementParams) {
	t.Helper()
	var metrics observability.Metrics
	store.SettlementMetrics = &metrics.Settlements
	db.SetMaxOpenConns(1)
	if err := store.SettleReservation(ctx, batch[0]); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	metrics.Handler(rec, nil)
	for _, want := range []string{
		`open_ads_dsp_settlement_duration_seconds_count{outcome="billable",stage="runtime_pair"} 1`,
		`open_ads_dsp_settlement_duration_seconds_count{outcome="billable",stage="lease_lock"} 0`,
	} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("normal pair did not use procedure, missing %s", want)
		}
	}
	swapped := batch[1]
	swapped.LeaseIDs = map[string]string{line + ":daily": ids[line+":lifetime"], line + ":lifetime": ids[line+":daily"]}
	if err := store.SettleReservation(ctx, swapped); !errors.Is(err, lease.ErrInvalidSettlement) {
		t.Fatalf("swapped daily and lifetime leases must be rejected: %v", err)
	}
	broken := batch[1]
	broken.LeaseIDs = map[string]string{line + ":daily": ids[line+":daily"], line + ":lifetime": randomUUIDString(t)}
	if err := store.SettleReservation(ctx, broken); !errors.Is(err, lease.ErrInvalidSettlement) {
		t.Fatalf("second scope failure: %v", err)
	}
	collision := batch[0]
	collision.ReservationID = randomUUIDString(t)
	if err := store.SettleReservation(ctx, collision); err == nil {
		t.Fatal("duplicate source must roll back both accounts")
	}
}

func TestRuntimeReserveLostReply(t *testing.T) {
	if lease.BidReserveTimeout != 25*time.Millisecond {
		t.Fatal(lease.BidReserveTimeout)
	}
	t.Run("caller", func(t *testing.T) { runLostReply(t, time.Second, 25*time.Millisecond) })
	t.Run("operation", func(t *testing.T) { runLostReply(t, lease.BidReserveTimeout, time.Second) })
}

func runLostReply(t *testing.T, operationTTL, callerTTL time.Duration) {
	db := newIntegrationDB(t)
	ctx := t.Context()
	tenant, line := randomHex(t, 16), randomHex(t, 16)
	seedLineItem(t, ctx, db, tenant, randomHex(t, 16), randomHex(t, 16), line, "USD")
	tenantID, lineID := hex.EncodeToString(tenant), hex.EncodeToString(line)
	store, err := lease.NewSQLBudgetStore(db, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, scope := range []string{"daily", "lifetime"} {
		if err := store.EnsureAccount(ctx, lineID, scope, now, "USD", 100); err != nil {
			t.Fatal(err)
		}
	}
	grants, err := store.AllocateRuntimeGrants(ctx, lineID, "owner", "request", 100, now)
	if err != nil || len(grants) != 2 {
		t.Fatal(grants, err)
	}
	for _, g := range grants {
		if ok, err := store.ClaimRuntimeInstall(ctx, g.LeaseID); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	exerciseLostReply(t, tenantID, grants, now, operationTTL, callerTTL)
	for _, step := range []struct {
		after       time.Duration
		count, held int
	}{
		{time.Minute, 0, 100}, {16 * time.Minute, 2, 0}, {17 * time.Minute, 0, 0},
	} {
		if n, err := store.ReclaimExpiredLeases(ctx, now.Add(step.after)); err != nil || n != step.count {
			t.Fatalf("reclaimed %d: %v", n, err)
		}
		var matched int
		err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM budget_account a JOIN budget_lease l
 ON l.tenant_id=a.tenant_id AND l.line_item_id=a.line_item_id AND l.budget_scope=a.budget_scope AND l.period_start=a.period_start
 WHERE a.tenant_id=? AND a.spent_micros=0 AND a.leased_micros=? AND l.held_micros=a.leased_micros
 AND a.spent_micros+a.leased_micros<=a.budget_limit_micros`, tenant, step.held).Scan(&matched)
		if err != nil || matched != 2 {
			t.Fatalf("after %s: %d balanced scopes: %v", step.after, matched, err)
		}
	}
}

func exerciseLostReply(t *testing.T, tenant string, grants []lease.LeaseGrant, now time.Time, operationTTL, callerTTL time.Duration) {
	t.Helper()
	client := &valkey.Client{Address: os.Getenv("DSP_VALKEY_TEST_ADDR"), Username: os.Getenv("DSP_VALKEY_TEST_USER"), Password: os.Getenv("DSP_VALKEY_TEST_PASSWORD")}
	if client.Address == "" {
		t.Skip("DSP_VALKEY_TEST_ADDR is not set")
	}
	defer closeTestResource(t, client)
	a, err := lease.NewValkeyBudgetAllocator(client, tenant, "owner")
	if err != nil {
		t.Fatal(err)
	}
	r, err := lease.NewValkeyReserver(a, 30*time.Second, 11*time.Minute, operationTTL, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := r.InstallRuntimeGrants(ctx, grants, []bool{true, true}); err != nil {
		t.Fatal(err)
	}
	demands := make([]lease.Demand, 0, len(grants))
	for _, g := range grants {
		demands = append(demands, lease.Demand{ScopeID: g.ScopeID, AmountMicros: 60})
	}
	// Stall only the reader of the warm connection after sending EVAL.
	bid, cancel := context.WithTimeout(ctx, callerTTL)
	defer cancel()
	client.ObserveStage = stallReserveRead(t, bid, operationTTL, callerTTL)
	id := randomUUIDString(t)
	_, err = r.ReserveForBid(bid, id, demands, now)
	if operationTTL < callerTTL && bid.Err() != nil {
		t.Fatal("caller expired before operation timeout")
	}
	if !errors.Is(err, os.ErrDeadlineExceeded) && !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lost reply: %v", err)
	}
	if _, err := r.ReserveForBid(ctx, randomUUIDString(t), demands, now); !errors.Is(err, lease.ErrInsufficientBudget) {
		t.Fatalf("second hold: %v", err)
	}
	if _, err := r.ReserveForBid(ctx, id, demands, now); err != nil {
		t.Fatalf("replay: %v", err)
	}
	client.ObserveStage = nil
	assertLostReplyBalances(t, client, tenant, grants)
}

func assertLostReplyBalances(t *testing.T, client *valkey.Client, tenant string, grants []lease.LeaseGrant) {
	t.Helper()
	ctx := t.Context()
	for _, g := range grants {
		for field, want := range map[string]string{"available_micros": "40", "held_micros": "60"} {
			got, err := client.Do(ctx, "HGET", "dsp:budget:runtime:{"+tenant+"}:"+g.LeaseID, field)
			if err != nil || got != want {
				t.Fatalf("%s %s=%v: %v", g.ScopeID, field, got, err)
			}
		}
	}
}

func stallReserveRead(t *testing.T, bid context.Context, operationTTL, callerTTL time.Duration) func(string, time.Duration, error) {
	stalled := false
	return func(stage string, elapsed time.Duration, err error) {
		t.Logf("reserve %s=%s failed=%t", stage, elapsed, err != nil)
		if stage == "write" && err == nil && bid.Err() == nil && !stalled {
			stalled = true
			if callerTTL < operationTTL {
				<-bid.Done()
			} else {
				time.Sleep(2 * operationTTL)
			}
		}
	}
}
