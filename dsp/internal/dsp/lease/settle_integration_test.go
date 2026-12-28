package lease_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
)

// newIntegrationDB connects to a real MariaDB instance. The test is skipped
// unless DSP_MARIADB_TEST_DSN is set, because the settlement path only makes
// sense against the real constraints and transactions.
func newIntegrationDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("DSP_MARIADB_TEST_DSN")
	if dsn == "" {
		t.Skip("DSP_MARIADB_TEST_DSN is not set")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { closeTestResource(t, db) })
	if err := db.PingContext(context.Background()); err != nil {
		t.Fatalf("ping database: %v", err)
	}
	return db
}

func randomHex(t *testing.T, size int) []byte {
	t.Helper()
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("read random: %v", err)
	}
	return buf
}

func randomUUIDString(t *testing.T) string {
	return hex.EncodeToString(randomHex(t, 16))
}

// seedLineItem creates the tenant/advertiser/campaign/line item rows a
// settlement needs to attribute spend, and removes them afterwards.
func seedLineItem(t *testing.T, ctx context.Context, db *sql.DB, tenant, advertiser, campaign, lineItem []byte, currency string) {
	t.Helper()
	now := time.Now().UTC()
	statements := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO tenant (tenant_id, display_name, status, default_currency, created_at, updated_at, version)
			VALUES (?, 'settle-integration', 'active', ?, ?, ?, 1)`, []any{tenant, currency, now, now}},
		{`INSERT INTO advertiser (tenant_id, advertiser_id, status, default_currency, version, updated_at)
			VALUES (?, ?, 'active', ?, 1, ?)`, []any{tenant, advertiser, currency, now}},
		{`INSERT INTO campaign (tenant_id, campaign_id, advertiser_id, status, starts_at, version, updated_at)
			VALUES (?, ?, ?, 'active', ?, 1, ?)`, []any{tenant, campaign, advertiser, now.Add(-time.Hour), now}},
		{`INSERT INTO line_item (tenant_id, line_item_id, campaign_id, status, currency, bid_cpm_micros,
			daily_budget_micros, lifetime_budget_micros, targeting_version, version, updated_at)
			VALUES (?, ?, ?, 'active', ?, 4200000, 100000000, 1000000000, 1, 1, ?)`,
			[]any{tenant, lineItem, campaign, currency, now}},
	}
	for _, statement := range statements {
		if _, err := db.ExecContext(ctx, statement.query, statement.args...); err != nil {
			t.Fatalf("seed fixture: %v", err)
		}
	}
	t.Cleanup(func() {
		tenantHex := hex.EncodeToString(tenant)
		cleanup := []string{
			`DELETE FROM dsp_notice_quarantine WHERE tenant_id = UNHEX(?)`,
			`DELETE FROM advertiser_spend_audit WHERE tenant_id = UNHEX(?)`,
			`DELETE FROM advertiser_spend_ledger WHERE tenant_id = UNHEX(?) AND entry_type = 'reversal'`,
			`DELETE FROM advertiser_spend_ledger WHERE tenant_id = UNHEX(?)`,
			`DELETE FROM dsp_delivery_event WHERE tenant_id = UNHEX(?)`,
			`DELETE FROM budget_reservation_settlement WHERE tenant_id = UNHEX(?)`,
			`DELETE FROM budget_lease WHERE tenant_id = UNHEX(?)`,
			`DELETE FROM budget_account WHERE tenant_id = UNHEX(?)`,
			`DELETE FROM line_item WHERE tenant_id = UNHEX(?)`,
			`DELETE FROM campaign WHERE tenant_id = UNHEX(?)`,
			`DELETE FROM advertiser WHERE tenant_id = UNHEX(?)`,
			`DELETE FROM tenant WHERE tenant_id = UNHEX(?)`,
		}
		for _, query := range cleanup {
			if _, err := db.ExecContext(context.WithoutCancel(ctx), query, tenantHex); err != nil {
				t.Logf("cleanup %q: %v", query, err)
			}
		}
	})
}

func TestSettlementRejectsInvalidRiskBeforeStorage(t *testing.T) {
	store := new(lease.SQLBudgetStore)
	for _, tc := range []struct {
		demands []lease.Demand
		actual  domain.Micros
	}{
		{nil, 0}, {[]lease.Demand{{AmountMicros: 0}}, 0}, {[]lease.Demand{{AmountMicros: 10}}, -1},
		{[]lease.Demand{{AmountMicros: 10}, {AmountMicros: 4}}, 5},
	} {
		err := store.SettleReservation(t.Context(), lease.SettlementParams{ReservationID: randomUUIDString(t), Outcome: lease.OutcomeBillable, ActualAmount: tc.actual, Demands: tc.demands})
		if !errors.Is(err, lease.ErrInvalidSettlement) {
			t.Fatalf("case %+v: %v", tc, err)
		}
	}
}

func TestSettleReservationPersistsBillableSpend(t *testing.T) {
	db := newIntegrationDB(t)
	ctx := context.Background()

	tenantBytes := randomHex(t, 16)
	advertiserBytes := randomHex(t, 16)
	campaignBytes := randomHex(t, 16)
	lineItemBytes := randomHex(t, 16)
	seedLineItem(t, ctx, db, tenantBytes, advertiserBytes, campaignBytes, lineItemBytes, "USD")

	tenantID := hex.EncodeToString(tenantBytes)
	lineItemID := hex.EncodeToString(lineItemBytes)
	store, err := lease.NewSQLBudgetStore(db, tenantID)
	if err != nil {
		t.Fatalf("new budget store: %v", err)
	}
	cache := enableTestSettlementCache(t, store)
	now := time.Now().UTC()
	if err := store.EnsureAccount(ctx, lineItemID, "daily", now, "USD", 10_000_000); err != nil {
		t.Fatalf("ensure account: %v", err)
	}
	grant, err := store.AllocateLease(ctx, lineItemID, "daily", now, "settle-test", 2500, 30*time.Second)
	if err != nil {
		t.Fatalf("allocate lease: %v", err)
	}

	params := lease.SettlementParams{
		TenantID:       tenantID,
		ReservationID:  randomUUIDString(t),
		Outcome:        lease.OutcomeBillable,
		ActualAmount:   domain.Micros(2500),
		Currency:       "USD",
		SourceEventKey: hex.EncodeToString(randomHex(t, 32)),
		Demands:        []lease.Demand{{ScopeID: grant.ScopeID, AmountMicros: 2500}},
		LeaseIDs:       map[string]string{grant.ScopeID: grant.LeaseID},
		EventID:        randomUUIDString(t),
		AuctionID:      "auction-settle-1",
		BidID:          "bid-settle-1",
		ImpID:          "1",
		OccurredAt:     now,
	}
	if err := store.SettleReservation(ctx, params); err != nil {
		t.Fatalf("settle billable reservation: %v", err)
	}

	assertBillableSpend(t, ctx, db, tenantBytes, advertiserBytes, campaignBytes, lineItemBytes, 2500, 1)

	if cache != nil {
		t.Run("committed receipt serves exact replay without database", func(t *testing.T) {
			assertCachedReplay(t, cache, tenantID, params)
		})
	}

	// A replay with the same terminal state must be an idempotent success.
	if err := store.SettleReservation(ctx, params); err != nil {
		t.Fatalf("replay billable settlement: %v", err)
	}
	assertBillableSpend(t, ctx, db, tenantBytes, advertiserBytes, campaignBytes, lineItemBytes, 2500, 1)

	assertDailySpend(t, ctx, db, tenantBytes, lineItemBytes)
}

func TestValkeyLeaseSettlementReplaysAgainstDurableLedger(t *testing.T) {
	db := newIntegrationDB(t)
	ctx := t.Context()
	tenant := randomHex(t, 16)
	lineItem := randomHex(t, 16)
	seedLineItem(t, ctx, db, tenant, randomHex(t, 16), randomHex(t, 16), lineItem, "USD")
	tenantID, lineItemID := hex.EncodeToString(tenant), hex.EncodeToString(lineItem)
	store, err := lease.NewSQLBudgetStore(db, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	params := lease.SettlementParams{
		TenantID: tenantID, ReservationID: randomUUIDString(t), Outcome: lease.OutcomeBillable,
		ActualAmount: 4200, Currency: "USD", SourceEventKey: randomUUIDString(t),
		LeaseIDs: make(map[string]string), EventID: randomUUIDString(t),
		AuctionID: "runtime-auction", BidID: "runtime-bid", ImpID: "1", OccurredAt: now,
	}
	for _, scope := range []string{"daily", "lifetime"} {
		if err := store.EnsureAccount(ctx, lineItemID, scope, now, "USD", 10_000_000); err != nil {
			t.Fatal(err)
		}
		scopeID := lineItemID + ":" + scope
		params.Demands = append(params.Demands, lease.Demand{ScopeID: scopeID, AmountMicros: 5000})
		params.LeaseIDs[scopeID] = "lease-" + scopeID
	}
	if err := store.SettleReservation(ctx, params); err != nil {
		t.Fatalf("first settlement: %v", err)
	}
	// Repeat the notice with a fresh store and connection pool, as when a
	// committed request is retried after the caller loses the response.
	restarted, err := lease.NewSQLBudgetStore(newIntegrationDB(t), tenantID)
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.SettleReservation(ctx, params); err != nil {
		t.Fatalf("replayed settlement: %v", err)
	}
	var leases, held, reserved int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(l.held_micros), 0), COALESCE(SUM(l.amount_micros), 0)
		FROM budget_reservation_settlement r
		JOIN budget_lease l ON l.tenant_id = r.tenant_id AND l.lease_id = r.lease_id
		WHERE r.tenant_id = ? AND l.status = 'settled' AND l.owner_instance = 'settlement'`, tenant).
		Scan(&leases, &held, &reserved); err != nil {
		t.Fatal(err)
	}
	if leases != 2 || held != 0 || reserved != 10_000 {
		t.Fatalf("audit leases = %d, held = %d, reserved = %d", leases, held, reserved)
	}
	var entries, spend int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(amount_micros), 0)
		FROM advertiser_spend_ledger WHERE tenant_id = ?`, tenant).Scan(&entries, &spend); err != nil {
		t.Fatal(err)
	}
	if entries != 1 || spend != 4200 {
		t.Fatalf("ledger entries = %d, spend = %d", entries, spend)
	}
}

func TestSettleReservationQuarantinesConflictingOutcome(t *testing.T) {
	db := newIntegrationDB(t)
	ctx := context.Background()

	tenantBytes := randomHex(t, 16)
	advertiserBytes := randomHex(t, 16)
	campaignBytes := randomHex(t, 16)
	lineItemBytes := randomHex(t, 16)
	seedLineItem(t, ctx, db, tenantBytes, advertiserBytes, campaignBytes, lineItemBytes, "USD")

	tenantID := hex.EncodeToString(tenantBytes)
	lineItemID := hex.EncodeToString(lineItemBytes)
	store, err := lease.NewSQLBudgetStore(db, tenantID)
	if err != nil {
		t.Fatalf("new budget store: %v", err)
	}
	now := time.Now().UTC()
	if err := store.EnsureAccount(ctx, lineItemID, "daily", now, "USD", 10_000_000); err != nil {
		t.Fatalf("ensure account: %v", err)
	}
	grant, err := store.AllocateLease(ctx, lineItemID, "daily", now, "settle-test", 2500, 30*time.Second)
	if err != nil {
		t.Fatalf("allocate lease: %v", err)
	}

	base := lease.SettlementParams{
		TenantID:       tenantID,
		ReservationID:  randomUUIDString(t),
		Outcome:        lease.OutcomeBillable,
		ActualAmount:   domain.Micros(2500),
		Currency:       "USD",
		SourceEventKey: hex.EncodeToString(randomHex(t, 32)),
		Demands:        []lease.Demand{{ScopeID: grant.ScopeID, AmountMicros: 2500}},
		LeaseIDs:       map[string]string{grant.ScopeID: grant.LeaseID},
		EventID:        randomUUIDString(t),
		AuctionID:      "auction-settle-2",
		BidID:          "bid-settle-2",
		ImpID:          "1",
		OccurredAt:     now,
	}
	if err := store.SettleReservation(ctx, base); err != nil {
		t.Fatalf("settle billable reservation: %v", err)
	}

	conflicting := base
	conflicting.Outcome = lease.OutcomeLoss
	conflicting.ActualAmount = 0
	if err := store.SettleReservation(ctx, conflicting); !errors.Is(err, lease.ErrReservationConflict) {
		t.Fatalf("conflicting settlement error = %v, want ErrReservationConflict", err)
	}

	var pending int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM dsp_notice_quarantine
		WHERE tenant_id = ? AND status = 'pending'`, tenantBytes).Scan(&pending); err != nil {
		t.Fatalf("count quarantine: %v", err)
	}
	if pending != 1 {
		t.Fatalf("pending quarantine rows = %d, want 1", pending)
	}
}

func TestSettleReservationRejectsNoticeAfterGrace(t *testing.T) {
	db := newIntegrationDB(t)
	ctx := context.Background()

	store, tenantBytes, _, now, grant := setupDailyLease(t, ctx, db, "grace-test")
	tenantID := hex.EncodeToString(tenantBytes)
	if _, err := db.ExecContext(ctx, `UPDATE budget_lease SET settlement_grace_until = ?
		WHERE tenant_id = ? AND lease_id = UNHEX(?)`,
		now.Add(-time.Minute), tenantBytes, grant.LeaseID); err != nil {
		t.Fatalf("expire grace: %v", err)
	}

	params := lease.SettlementParams{
		TenantID:       tenantID,
		ReservationID:  randomUUIDString(t),
		Outcome:        lease.OutcomeBillable,
		ActualAmount:   domain.Micros(2500),
		Currency:       "USD",
		SourceEventKey: hex.EncodeToString(randomHex(t, 32)),
		Demands:        []lease.Demand{{ScopeID: grant.ScopeID, AmountMicros: 2500}},
		LeaseIDs:       map[string]string{grant.ScopeID: grant.LeaseID},
		EventID:        randomUUIDString(t),
		AuctionID:      "auction-grace",
		BidID:          "bid-grace",
		ImpID:          "1",
		OccurredAt:     now,
	}
	if err := store.SettleReservation(ctx, params); !errors.Is(err, lease.ErrSettlementExpired) {
		t.Fatalf("late notice error = %v, want ErrSettlementExpired", err)
	}

	var quarantine, settlements, spends int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM dsp_notice_quarantine
		WHERE tenant_id = ? AND reason_code = 'grace_expired'`, tenantBytes).Scan(&quarantine); err != nil {
		t.Fatalf("count quarantine: %v", err)
	}
	if quarantine != 1 {
		t.Fatalf("quarantine rows = %d, want 1", quarantine)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM budget_reservation_settlement WHERE tenant_id = ?`, tenantBytes).Scan(&settlements); err != nil {
		t.Fatalf("count settlements: %v", err)
	}
	if settlements != 0 {
		t.Fatalf("settlements = %d, want 0", settlements)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM advertiser_spend_ledger WHERE tenant_id = ?`, tenantBytes).Scan(&spends); err != nil {
		t.Fatalf("count spend ledger: %v", err)
	}
	if spends != 0 {
		t.Fatalf("spend entries = %d, want 0", spends)
	}
}

func TestSettleReservationRequiresEveryScope(t *testing.T) {
	db := newIntegrationDB(t)
	ctx := context.Background()

	store, tenantBytes, lineItemID, now, grant := setupDailyLease(t, ctx, db, "scope-test")
	tenantID := hex.EncodeToString(tenantBytes)

	lifetimeScope := lineItemID + ":lifetime"
	params := lease.SettlementParams{
		TenantID:       tenantID,
		ReservationID:  randomUUIDString(t),
		Outcome:        lease.OutcomeBillable,
		ActualAmount:   domain.Micros(2500),
		Currency:       "USD",
		SourceEventKey: hex.EncodeToString(randomHex(t, 32)),
		Demands: []lease.Demand{
			{ScopeID: grant.ScopeID, AmountMicros: 2500},
			{ScopeID: lifetimeScope, AmountMicros: 2500},
		},
		LeaseIDs:   map[string]string{grant.ScopeID: grant.LeaseID},
		EventID:    randomUUIDString(t),
		AuctionID:  "auction-scope",
		BidID:      "bid-scope",
		ImpID:      "1",
		OccurredAt: now,
	}
	if err := store.SettleReservation(ctx, params); !errors.Is(err, lease.ErrInvalidSettlement) {
		t.Fatalf("missing scope error = %v, want ErrInvalidSettlement", err)
	}

	var settlements, spends int
	var spent int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM budget_reservation_settlement WHERE tenant_id = ?`, tenantBytes).Scan(&settlements); err != nil {
		t.Fatalf("count settlements: %v", err)
	}
	if settlements != 0 {
		t.Fatalf("settlements = %d, want 0 (all-or-nothing)", settlements)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM advertiser_spend_ledger WHERE tenant_id = ?`, tenantBytes).Scan(&spends); err != nil {
		t.Fatalf("count spend ledger: %v", err)
	}
	if spends != 0 {
		t.Fatalf("spend entries = %d, want 0", spends)
	}
	if err := db.QueryRowContext(ctx, `SELECT spent_micros FROM budget_account
		WHERE tenant_id = ? AND budget_scope = 'daily'`, tenantBytes).Scan(&spent); err != nil {
		t.Fatalf("read spent: %v", err)
	}
	if spent != 0 {
		t.Fatalf("spent_micros = %d, want 0 after a rolled back settlement", spent)
	}
}

func TestAppendSpendReversalRules(t *testing.T) {
	db := newIntegrationDB(t)
	ctx := context.Background()

	store, tenantBytes, _, now, grant := setupDailyLease(t, ctx, db, "reversal-test")
	tenantID := hex.EncodeToString(tenantBytes)
	if err := store.SettleReservation(ctx, lease.SettlementParams{
		TenantID:       tenantID,
		ReservationID:  randomUUIDString(t),
		Outcome:        lease.OutcomeBillable,
		ActualAmount:   domain.Micros(2500),
		Currency:       "USD",
		SourceEventKey: hex.EncodeToString(randomHex(t, 32)),
		Demands:        []lease.Demand{{ScopeID: grant.ScopeID, AmountMicros: 2500}},
		LeaseIDs:       map[string]string{grant.ScopeID: grant.LeaseID},
		EventID:        randomUUIDString(t),
		AuctionID:      "auction-reversal",
		BidID:          "bid-reversal",
		ImpID:          "1",
		OccurredAt:     now,
	}); err != nil {
		t.Fatalf("settle billable: %v", err)
	}

	entries, err := store.ListSpendLedger(ctx, 10)
	if err != nil || len(entries) != 1 {
		t.Fatalf("list spend ledger: %v (%d entries)", err, len(entries))
	}
	original := entries[0]

	// Force the audit INSERT to fail after the ledger INSERT (strict MariaDB).
	if _, err := store.AppendSpendReversalWithAudit(ctx, original.EntryID, 2500, "audit failure", strings.Repeat("x", 65), ""); err == nil || !strings.Contains(err.Error(), "insert spend reversal audit") {
		t.Fatalf("expected audit rejection: %v", err)
	}
	exerciseSpendReversals(t, ctx, store, original.EntryID)
	entries, err = store.ListSpendLedger(ctx, 10)
	if err != nil {
		t.Fatalf("list spend ledger: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("spend rows = %d, want 3", len(entries))
	}
	reversed := int64(0)
	for _, entry := range entries {
		if entry.EntryType == "reversal" {
			reversed += -entry.AmountMicros
			if entry.Reverses != original.EntryID {
				t.Fatalf("reversal %s references %q, want %q", entry.EntryID, entry.Reverses, original.EntryID)
			}
		}
	}
	if reversed != 2500 {
		t.Fatalf("cumulative reversed = %d, want 2500", reversed)
	}
}

func TestRecordWinNoticeIsIdempotentAndNeverSpends(t *testing.T) {
	db := newIntegrationDB(t)
	ctx := context.Background()

	tenantBytes := randomHex(t, 16)
	advertiserBytes := randomHex(t, 16)
	campaignBytes := randomHex(t, 16)
	lineItemBytes := randomHex(t, 16)
	seedLineItem(t, ctx, db, tenantBytes, advertiserBytes, campaignBytes, lineItemBytes, "USD")

	tenantID := hex.EncodeToString(tenantBytes)
	store, err := lease.NewSQLBudgetStore(db, tenantID)
	if err != nil {
		t.Fatalf("new budget store: %v", err)
	}
	notice := lease.WinNotice{
		ReservationID: randomUUIDString(t),
		LineItemID:    hex.EncodeToString(lineItemBytes),
		AuctionID:     "auction-win",
		BidID:         "bid-win",
		ImpID:         "1",
		Currency:      "USD",
		OccurredAt:    time.Now().UTC(),
	}
	if err := store.RecordWinNotice(ctx, notice); err != nil {
		t.Fatalf("record win: %v", err)
	}
	if err := store.RecordWinNotice(ctx, notice); err != nil {
		t.Fatalf("record win replay: %v", err)
	}

	var events int
	var eventType string
	var amount sql.NullInt64
	var advertiserRead, lineItemRead []byte
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM dsp_delivery_event WHERE tenant_id = ?`, tenantBytes).Scan(&events); err != nil {
		t.Fatalf("count win events: %v", err)
	}
	if events != 1 {
		t.Fatalf("win events = %d, want 1", events)
	}
	if err := db.QueryRowContext(ctx, `SELECT event_type, amount_micros, advertiser_id, line_item_id
		FROM dsp_delivery_event WHERE tenant_id = ?`, tenantBytes).Scan(&eventType, &amount, &advertiserRead, &lineItemRead); err != nil {
		t.Fatalf("read win event: %v", err)
	}
	if eventType != "win" || amount.Valid {
		t.Fatalf("win event = %s amount valid=%v, want win with NULL amount", eventType, amount.Valid)
	}
	if hex.EncodeToString(advertiserRead) != hex.EncodeToString(advertiserBytes) ||
		hex.EncodeToString(lineItemRead) != hex.EncodeToString(lineItemBytes) {
		t.Fatalf("win event attribution does not match the seeded line item")
	}

	assertNoWinSpend(t, ctx, db, tenantBytes)
}

func TestSpendAuditRecordsOperatorAndReason(t *testing.T) {
	db := newIntegrationDB(t)
	ctx := context.Background()

	tenantBytes := randomHex(t, 16)
	advertiserBytes := randomHex(t, 16)
	campaignBytes := randomHex(t, 16)
	lineItemBytes := randomHex(t, 16)
	seedLineItem(t, ctx, db, tenantBytes, advertiserBytes, campaignBytes, lineItemBytes, "USD")

	tenantID := hex.EncodeToString(tenantBytes)
	store, err := lease.NewSQLBudgetStore(db, tenantID)
	if err != nil {
		t.Fatalf("new budget store: %v", err)
	}
	now := time.Now().UTC()
	if err := store.EnsureAccount(ctx, hex.EncodeToString(lineItemBytes), "daily", now, "USD", 10_000_000); err != nil {
		t.Fatalf("ensure account: %v", err)
	}
	grant, err := store.AllocateLease(ctx, hex.EncodeToString(lineItemBytes), "daily", now, "audit-test", 2500, 30*time.Second)
	if err != nil {
		t.Fatalf("allocate lease: %v", err)
	}
	if err := store.SettleReservation(ctx, lease.SettlementParams{
		TenantID:       tenantID,
		ReservationID:  randomUUIDString(t),
		Outcome:        lease.OutcomeBillable,
		ActualAmount:   domain.Micros(2500),
		Currency:       "USD",
		SourceEventKey: hex.EncodeToString(randomHex(t, 32)),
		Demands:        []lease.Demand{{ScopeID: grant.ScopeID, AmountMicros: 2500}},
		LeaseIDs:       map[string]string{grant.ScopeID: grant.LeaseID},
		EventID:        randomUUIDString(t),
		AuctionID:      "auction-audit",
		BidID:          "bid-audit",
		ImpID:          "1",
		OccurredAt:     now,
	}); err != nil {
		t.Fatalf("settle billable: %v", err)
	}
	entries, err := store.ListSpendLedger(ctx, 10)
	if err != nil || len(entries) != 1 {
		t.Fatalf("list spend ledger: %v (%d entries)", err, len(entries))
	}

	if _, err := store.AppendSpendReversalWithAudit(ctx, entries[0].EntryID, domain.Micros(500),
		"operator correction", "finance.sandbox", "req-7"); err != nil {
		t.Fatalf("append reversal: %v", err)
	}
	audit, err := store.ListSpendAudit(ctx, 10)
	if err != nil {
		t.Fatalf("list spend audit: %v", err)
	}
	if len(audit) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(audit))
	}
	if audit[0].Action != "reversal" || audit[0].AmountMicros != -500 ||
		audit[0].Actor != "finance.sandbox" || audit[0].RequestID != "req-7" {
		t.Fatalf("audit row = %+v", audit[0])
	}
}

func TestSettleReservationQuarantinesLeaseUnderflow(t *testing.T) {
	db := newIntegrationDB(t)
	ctx := context.Background()

	store, tenantBytes, _, now, grant := setupDailyLease(t, ctx, db, "drift-test")
	tenantID := hex.EncodeToString(tenantBytes)
	// Simulate Valkey/MariaDB drift: the account no longer carries the hold.
	if _, err := db.ExecContext(ctx, `UPDATE budget_account SET leased_micros = 0
		WHERE tenant_id = ? AND budget_scope = 'daily'`, tenantBytes); err != nil {
		t.Fatalf("simulate drift: %v", err)
	}

	if err := store.SettleReservation(ctx, lease.SettlementParams{
		TenantID:       tenantID,
		ReservationID:  randomUUIDString(t),
		Outcome:        lease.OutcomeBillable,
		ActualAmount:   domain.Micros(2500),
		Currency:       "USD",
		SourceEventKey: hex.EncodeToString(randomHex(t, 32)),
		Demands:        []lease.Demand{{ScopeID: grant.ScopeID, AmountMicros: 2500}},
		LeaseIDs:       map[string]string{grant.ScopeID: grant.LeaseID},
		EventID:        randomUUIDString(t),
		AuctionID:      "auction-drift",
		BidID:          "bid-drift",
		ImpID:          "1",
		OccurredAt:     now,
	}); err != nil {
		t.Fatalf("settle with drift: %v", err)
	}

	var quarantined int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM dsp_notice_quarantine
		WHERE tenant_id = ? AND reason_code = 'leased_underflow'`, tenantBytes).Scan(&quarantined); err != nil {
		t.Fatalf("count drift quarantine: %v", err)
	}
	if quarantined != 1 {
		t.Fatalf("underflow quarantine rows = %d, want 1", quarantined)
	}

	var spent int64
	if err := db.QueryRowContext(ctx, `SELECT spent_micros FROM budget_account
		WHERE tenant_id = ? AND budget_scope = 'daily'`, tenantBytes).Scan(&spent); err != nil {
		t.Fatalf("read spent: %v", err)
	}
	if spent != 2500 {
		t.Fatalf("spent_micros = %d, want 2500 (money must still be recorded)", spent)
	}
}

func TestConcurrentSettlementSharedAccount(t *testing.T) {
	db := newIntegrationDB(t)
	db.SetMaxOpenConns(8)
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
	if err := store.EnsureAccount(ctx, line, "daily", now, "USD", count*2500); err != nil {
		t.Fatal(err)
	}
	batch := sharedAccountBatch(t, ctx, store, id, line, now, count)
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
	t.Logf("settlement batch %d us", time.Since(start).Microseconds())
	for _, p := range batch[:2] {
		if err := store.SettleReservation(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	var held, spent, entries, drift int64
	if err := db.QueryRowContext(ctx, `SELECT leased_micros, spent_micros,
 (SELECT COUNT(*) FROM advertiser_spend_ledger WHERE tenant_id=?),
 (SELECT COUNT(*) FROM dsp_notice_quarantine WHERE tenant_id=?)
 FROM budget_account WHERE tenant_id=?`, tenant, tenant, tenant).Scan(&held, &spent, &entries, &drift); err != nil {
		t.Fatal(err)
	}
	if held != 0 || spent != count/2*2000 || entries != count/2 || drift != 0 {
		t.Fatalf("held=%d spent=%d entries=%d drift=%d", held, spent, entries, drift)
	}
}

func TestConcurrentLossReplayAcrossStores(t *testing.T) {
	db := newIntegrationDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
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
	if err := a.EnsureAccount(ctx, line, "daily", now, "USD", 10000); err != nil {
		t.Fatal(err)
	}
	grant, err := a.AllocateLease(ctx, line, "daily", now, "replay", 5000, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	p := lease.SettlementParams{TenantID: id, ReservationID: randomUUIDString(t), Outcome: lease.OutcomeLoss, Currency: "USD",
		SourceEventKey: "loss:" + randomUUIDString(t), Demands: []lease.Demand{{ScopeID: grant.ScopeID, AmountMicros: 2500}},
		LeaseIDs: map[string]string{grant.ScopeID: grant.LeaseID}}
	replayAcrossStores(t, ctx, db, tenant, grant, a, b, p)
	// The same source event for a different reservation is a collision,
	// not a replay. Its attempted lease and account updates must roll back.
	collision := p
	collision.ReservationID = randomUUIDString(t)
	if err := b.SettleReservation(ctx, collision); err == nil {
		t.Fatal("source collision accepted as replay")
	}
	var leased, spent, count int64
	if err := db.QueryRowContext(ctx, `SELECT leased_micros,spent_micros,(SELECT COUNT(*) FROM budget_reservation_settlement WHERE tenant_id=?) FROM budget_account WHERE tenant_id=?`, tenant, tenant).Scan(&leased, &spent, &count); err != nil {
		t.Fatal(err)
	}
	if leased != 2500 || spent != 0 || count != 1 {
		t.Fatalf("leased=%d spent=%d count=%d", leased, spent, count)
	}
}

func closeTestResource(t *testing.T, resource io.Closer) {
	t.Helper()
	if err := resource.Close(); err != nil {
		t.Error(err)
	}
}

func rollbackTestTx(t *testing.T, tx *sql.Tx) {
	t.Helper()
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		t.Error(err)
	}
}

func enableTestSettlementCache(t *testing.T, store *lease.SQLBudgetStore) *valkey.Client {
	t.Helper()
	cacheAddr := os.Getenv("DSP_VALKEY_TEST_ADDR")
	var cache *valkey.Client
	if cacheAddr != "" {
		cache = &valkey.Client{Address: cacheAddr, Username: os.Getenv("DSP_VALKEY_TEST_USER"), Password: os.Getenv("DSP_VALKEY_TEST_PASSWORD")}
		t.Cleanup(func() { closeTestResource(t, cache) })
		if result, err := cache.Do(t.Context(), "PING"); err != nil || result != "PONG" {
			t.Fatalf("test Valkey PING = %v, %v", result, err)
		}
		store.EnableSettlementCache(cache, "integration-original")
	}
	return cache
}

func assertBillableSpend(t *testing.T, ctx context.Context, db *sql.DB, tenantBytes, advertiserBytes, campaignBytes, lineItemBytes []byte, wantAmount int64, wantEntries int) {
	t.Helper()
	var entries int
	var amount int64
	var advertiserRead, campaignRead, lineItemRead []byte
	var entryType string
	row := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM advertiser_spend_ledger WHERE tenant_id = ?`, tenantBytes)
	if err := row.Scan(&entries); err != nil {
		t.Fatalf("count spend ledger: %v", err)
	}
	if entries != wantEntries {
		t.Fatalf("spend ledger entries = %d, want %d", entries, wantEntries)
	}
	row = db.QueryRowContext(ctx, `SELECT amount_micros, advertiser_id, campaign_id, line_item_id, entry_type
			FROM advertiser_spend_ledger WHERE tenant_id = ?`, tenantBytes)
	if err := row.Scan(&amount, &advertiserRead, &campaignRead, &lineItemRead, &entryType); err != nil {
		t.Fatalf("read spend ledger: %v", err)
	}
	if amount != wantAmount {
		t.Fatalf("spend amount = %d, want %d", amount, wantAmount)
	}
	if entryType != "billable" {
		t.Fatalf("entry type = %q, want billable", entryType)
	}
	if hex.EncodeToString(advertiserRead) != hex.EncodeToString(advertiserBytes) ||
		hex.EncodeToString(campaignRead) != hex.EncodeToString(campaignBytes) ||
		hex.EncodeToString(lineItemRead) != hex.EncodeToString(lineItemBytes) {
		t.Fatalf("spend attribution does not match the seeded line item")
	}
	var deliveries, settlements int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM dsp_delivery_event WHERE tenant_id = ?`, tenantBytes).Scan(&deliveries); err != nil {
		t.Fatalf("count delivery events: %v", err)
	}
	if deliveries != 1 {
		t.Fatalf("delivery events = %d, want 1", deliveries)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM budget_reservation_settlement WHERE tenant_id = ?`, tenantBytes).Scan(&settlements); err != nil {
		t.Fatalf("count settlements: %v", err)
	}
	if settlements != 1 {
		t.Fatalf("settlements = %d, want 1", settlements)
	}
}

func assertCachedReplay(t *testing.T, cache *valkey.Client, tenantID string, params lease.SettlementParams) {
	t.Helper()
	closedDB := newIntegrationDB(t)
	if err := closedDB.Close(); err != nil {
		t.Fatal(err)
	}
	replay, err := lease.NewSQLBudgetStore(closedDB, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	replay.EnableSettlementCache(cache, "integration-original")
	if err := replay.SettleReservation(t.Context(), params); err != nil {
		t.Fatalf("cached replay: %v", err)
	}
	conflict := params
	conflict.ActualAmount++
	if err := replay.SettleReservation(t.Context(), conflict); err == nil {
		t.Fatal("receipt accepted a different amount without a database")
	}
	replay.EnableSettlementCache(cache, "integration-after-restore")
	if err := replay.SettleReservation(t.Context(), params); err == nil {
		t.Fatal("receipt survived an epoch rotation")
	}
}

func assertDailySpend(t *testing.T, ctx context.Context, db *sql.DB, tenantBytes, lineItemBytes []byte) {
	t.Helper()
	// Spend and the leased hold must both leave the account.
	var spent, leased int64
	if err := db.QueryRowContext(ctx, `SELECT spent_micros, leased_micros FROM budget_account
		WHERE tenant_id = ? AND line_item_id = ? AND budget_scope = 'daily'`, tenantBytes, lineItemBytes).Scan(&spent, &leased); err != nil {
		t.Fatalf("read budget account: %v", err)
	}
	if spent != 2500 {
		t.Fatalf("spent_micros = %d, want 2500", spent)
	}
	if leased != 0 {
		t.Fatalf("leased_micros = %d, want 0", leased)
	}
}

func setupDailyLease(t *testing.T, ctx context.Context, db *sql.DB, owner string) (*lease.SQLBudgetStore, []byte, string, time.Time, lease.LeaseGrant) {
	t.Helper()
	tenantBytes := randomHex(t, 16)
	advertiserBytes := randomHex(t, 16)
	campaignBytes := randomHex(t, 16)
	lineItemBytes := randomHex(t, 16)
	seedLineItem(t, ctx, db, tenantBytes, advertiserBytes, campaignBytes, lineItemBytes, "USD")

	tenantID := hex.EncodeToString(tenantBytes)
	lineItemID := hex.EncodeToString(lineItemBytes)
	store, err := lease.NewSQLBudgetStore(db, tenantID)
	if err != nil {
		t.Fatalf("new budget store: %v", err)
	}
	now := time.Now().UTC()
	if err := store.EnsureAccount(ctx, lineItemID, "daily", now, "USD", 10_000_000); err != nil {
		t.Fatalf("ensure account: %v", err)
	}
	grant, err := store.AllocateLease(ctx, lineItemID, "daily", now, owner, 2500, 30*time.Second)
	if err != nil {
		t.Fatalf("allocate lease: %v", err)
	}
	return store, tenantBytes, lineItemID, now, grant
}

func exerciseSpendReversals(t *testing.T, ctx context.Context, store *lease.SQLBudgetStore, entryID string) {
	t.Helper()
	partial, err := store.AppendSpendReversal(ctx, entryID, domain.Micros(1000), "partial refund")
	if err != nil {
		t.Fatalf("partial reversal: %v", err)
	}
	replay, err := store.AppendSpendReversal(ctx, entryID, domain.Micros(1000), "partial refund")
	if err != nil {
		t.Fatalf("replayed reversal: %v", err)
	}
	if replay != partial {
		t.Fatalf("replayed reversal = %s, want %s", replay, partial)
	}
	if _, err := store.AppendSpendReversal(ctx, entryID, domain.Micros(2000), "over-refund"); !errors.Is(err, lease.ErrInvalidSettlement) {
		t.Fatalf("over reversal error = %v, want ErrInvalidSettlement", err)
	}
	if _, err := store.AppendSpendReversal(ctx, randomUUIDString(t), domain.Micros(1), "missing"); !errors.Is(err, lease.ErrSpendEntryNotFound) {
		t.Fatalf("missing entry error = %v, want ErrSpendEntryNotFound", err)
	}

	final, err := store.AppendSpendReversal(ctx, entryID, domain.Micros(1500), "final refund")
	if err != nil {
		t.Fatalf("final reversal: %v", err)
	}
	if again, err := store.AppendSpendReversal(ctx, entryID, 1500, "final refund"); err != nil || again != final {
		t.Fatalf("replay at limit: %s %v", again, err)
	}
}

func assertNoWinSpend(t *testing.T, ctx context.Context, db *sql.DB, tenantBytes []byte) {
	t.Helper()
	var spends, settlements int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM advertiser_spend_ledger WHERE tenant_id = ?`, tenantBytes).Scan(&spends); err != nil {
		t.Fatalf("count spend ledger: %v", err)
	}
	if spends != 0 {
		t.Fatalf("spend entries = %d, want 0 for a non-billable win", spends)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM budget_reservation_settlement WHERE tenant_id = ?`, tenantBytes).Scan(&settlements); err != nil {
		t.Fatalf("count settlements: %v", err)
	}
	if settlements != 0 {
		t.Fatalf("settlements = %d, want 0 for a non-billable win", settlements)
	}
}

func sharedAccountBatch(t *testing.T, ctx context.Context, store *lease.SQLBudgetStore, id, line string, now time.Time, count int) []lease.SettlementParams {
	t.Helper()
	batch := make([]lease.SettlementParams, 0, count)
	for i := range count {
		grant, err := store.AllocateLease(ctx, line, "daily", now, "shared", 2500, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		p := lease.SettlementParams{
			TenantID:       id,
			ReservationID:  randomUUIDString(t),
			Outcome:        lease.OutcomeBillable,
			ActualAmount:   2000,
			Currency:       "USD",
			SourceEventKey: hex.EncodeToString(randomHex(t, 32)),
			Demands:        []lease.Demand{{ScopeID: grant.ScopeID, AmountMicros: 2500}},
			LeaseIDs:       map[string]string{grant.ScopeID: grant.LeaseID},
			EventID:        randomUUIDString(t),
			AuctionID:      randomUUIDString(t),
			BidID:          randomUUIDString(t),
			ImpID:          "1",
			OccurredAt:     now,
		}
		if i%2 == 0 {
			p.Outcome, p.ActualAmount = lease.OutcomeLoss, 0
		}
		batch = append(batch, p)
	}
	return batch
}

func replayAcrossStores(t *testing.T, ctx context.Context, db *sql.DB, tenant []byte, grant lease.LeaseGrant, a, b *lease.SQLBudgetStore, p lease.SettlementParams) {
	t.Helper()
	// Hold the row until both replicas have opened their transactions.
	blocker, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rollbackTestTx(t, blocker)
	var held int64
	if err := blocker.QueryRowContext(ctx, "SELECT held_micros FROM budget_lease WHERE tenant_id=? AND lease_id=UNHEX(?) FOR UPDATE", tenant, grant.LeaseID).Scan(&held); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	for _, store := range []*lease.SQLBudgetStore{a, b} {
		go func() { done <- store.SettleReservation(ctx, p) }()
	}
	for db.Stats().InUse < 3 && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(30 * time.Millisecond)
	if err := blocker.Rollback(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}
