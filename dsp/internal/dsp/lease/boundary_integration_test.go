package lease_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
)

func TestRenewDuringOutstandingHold(t *testing.T) {
	addr := os.Getenv("DSP_VALKEY_TEST_ADDR")
	if addr == "" {
		t.Skip("DSP_VALKEY_TEST_ADDR is not set")
	}
	client := &valkey.Client{Address: addr, Username: os.Getenv("DSP_VALKEY_TEST_USER"), Password: os.Getenv("DSP_VALKEY_TEST_PASSWORD")}
	defer closeTestResource(t, client)
	a, err := lease.NewValkeyBudgetAllocator(client, randomUUIDString(t), "owner")
	if err != nil {
		t.Fatal(err)
	}
	r, err := lease.NewValkeyReserver(a, time.Minute, 10*time.Minute, time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	ctx := t.Context()
	g := lease.LeaseGrant{ScopeID: "daily", LeaseID: "legacy-" + randomUUIDString(t), Available: 100, ExpiresAt: now.Add(time.Minute)}
	if err = r.InstallLease(ctx, g); err != nil {
		t.Fatal(err)
	}
	id := randomUUIDString(t)
	if _, err = r.ReserveForBid(ctx, id, []lease.Demand{{ScopeID: g.ScopeID, AmountMicros: 70}}, now); err != nil {
		t.Fatal(err)
	}
	later := g.ExpiresAt.Add(time.Second)
	g.ExpiresAt = later.Add(time.Minute)
	if err = r.InstallLease(ctx, g); err != nil {
		t.Fatal(err)
	}
	if n, readErr := r.AvailableForBid(ctx, g.ScopeID, later); readErr != nil || n != 30 {
		t.Fatal(n, readErr)
	}
	// Loss releases the hold without minting new local credit.
	for range 2 {
		if _, err = r.Settle(id, lease.OutcomeLoss, 0, later); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = r.Settle(id, lease.OutcomeBillable, 70, later); !errors.Is(err, lease.ErrReservationConflict) {
		t.Fatal(err)
	}
	if n, readErr := r.AvailableForBid(ctx, g.ScopeID, later); readErr != nil || n != 30 {
		t.Fatal(n, readErr)
	}
	if _, err = r.Settle(randomUUIDString(t), lease.OutcomeLoss, 0, later); err == nil {
		t.Fatal("unknown hold")
	}
}

func spendCall(ctx context.Context, h http.Handler, method, path, body, auth string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(ctx, method, "/admin/v1/spend-ledger"+path, strings.NewReader(body))
	req.Header.Set("Authorization", auth)
	req.Header.Set("X-Actor", "reviewer")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestSpendHandlerRejections(t *testing.T) {
	h := lease.NewAdminHandler(&lease.SQLBudgetStore{}, "secret")
	for _, tc := range []struct {
		method, path, body, auth string
		status                   int
	}{
		{"OPTIONS", "", "", "", 204}, {"GET", "", "", "", 401}, {"GET", "", "", "Bearer wrong", 401},
		{"GET", "?limit=0", "", "Bearer secret", 400}, {"GET", "/audit?limit=201", "", "Bearer secret", 400},
		{"POST", "/x/reversal", "{}", "Bearer secret", 400}, {"POST", "/x/reversal", `{"reason":"x","amount_micros":0}`, "Bearer secret", 422},
		{"GET", "/unknown", "", "Bearer secret", 404},
	} {
		w := spendCall(t.Context(), h, tc.method, tc.path, tc.body, tc.auth)
		if w.Code != tc.status {
			t.Errorf("%s %s: %d", tc.method, tc.path, w.Code)
		}
	}
	if w := spendCall(t.Context(), lease.NewAdminHandler(nil), "GET", "", "", ""); w.Code != 503 {
		t.Fatal(w.Code)
	}
}

func TestSpendHandlerCompetingReversals(t *testing.T) {
	ctx := t.Context()
	db := newIntegrationDB(t)
	store, _, _, now, g := setupDailyLease(t, ctx, db, "admin")
	if err := store.SettleReservation(ctx, lease.SettlementParams{
		ReservationID: randomUUIDString(t), Outcome: lease.OutcomeBillable, ActualAmount: 2500, Currency: "USD",
		SourceEventKey: randomUUIDString(t), Demands: []lease.Demand{{ScopeID: g.ScopeID, AmountMicros: 2500}},
		LeaseIDs: map[string]string{g.ScopeID: g.LeaseID}, EventID: randomUUIDString(t), AuctionID: "auction", BidID: "bid", ImpID: "imp", OccurredAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	h := lease.NewAdminHandler(store, "secret")
	const auth = "Bearer secret"
	w := spendCall(ctx, h, "GET", "?limit=1", "", auth)
	var entries []lease.SpendEntry
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &entries) != nil || len(entries) != 1 {
		t.Fatal(w.Body)
	}
	path := "/" + entries[0].EntryID + "/reversal"
	raceReversals(t, h, path)
	w = spendCall(ctx, h, "GET", "/audit?limit=10", "", auth)
	var audit []lease.SpendAuditEntry
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &audit) != nil || len(audit) != 1 {
		t.Fatal(w.Body)
	}
	if audit[0].Actor != "service:dsp-admin" || audit[0].Reverses != entries[0].EntryID || audit[0].AmountMicros != -2000 {
		t.Fatal(audit)
	}
	checkKeyedReversal(t, h, path)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	for _, route := range []string{"", "/audit"} {
		if result := spendCall(cancelled, h, "GET", route, "", auth); result.Code != 503 {
			t.Fatal(result.Code)
		}
	}
	if result := spendCall(cancelled, h, "POST", path, `{"reason":"cancel","amount_micros":1}`, auth); result.Code != 503 {
		t.Fatal(result.Code)
	}
}

func raceReversals(t *testing.T, h http.Handler, path string) {
	t.Helper()
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for _, body := range []string{`{"reason":"one","amount_micros":2000}`, `{"reason":"two","amount_micros":2000}`} {
		wg.Go(func() { codes <- spendCall(t.Context(), h, "POST", path, body, "Bearer secret").Code })
	}
	wg.Wait()
	a, b := <-codes, <-codes
	if min(a, b) != 201 || max(a, b) != 422 {
		t.Fatal(a, b)
	}
}

func TestRuntimeRenewalRollsBackFirstScope(t *testing.T) {
	db := newIntegrationDB(t)
	ctx := t.Context()
	store, _, line, now, _ := setupDailyLease(t, ctx, db, "existing")
	if err := store.EnsureAccount(ctx, line, "lifetime", now, "USD", 100); err != nil {
		t.Fatal(err)
	}
	now = now.Truncate(24 * time.Hour).Add(12 * time.Hour)
	grants, err := store.AllocateRuntimeGrants(ctx, line, "owner", "first", 100, now)
	if err != nil {
		t.Fatal(err)
	}
	expiry := func() time.Time {
		var result time.Time
		if scanErr := db.QueryRowContext(ctx, "SELECT expires_at FROM budget_lease WHERE lease_id=UNHEX(?)", grants[0].LeaseID).Scan(&result); scanErr != nil {
			t.Fatal(scanErr)
		}
		return result
	}
	before := expiry()
	broken := append([]lease.LeaseGrant(nil), grants...)
	broken[1].LeaseID = randomUUIDString(t)
	at := now.Add(time.Second)
	if _, err = store.RenewRuntimeGrants(ctx, broken, "owner", at); !errors.Is(err, lease.ErrInvalidLease) {
		t.Fatal(err)
	}
	if after := expiry(); !before.Equal(after) {
		t.Fatal("partial renewal", before, after)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = store.RenewRuntimeGrants(cancelled, grants, "owner", now); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err = store.AllocateRuntimeGrants(cancelled, line, "owner", "second", 100, now); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err = store.ClaimRuntimeInstall(cancelled, grants[0].LeaseID); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestValkeyOperationsFailClosed(t *testing.T) {
	if _, err := lease.NewValkeyBudgetAllocator(nil, "tenant", "owner"); err == nil {
		t.Fatal("missing client")
	}
	if _, err := lease.NewValkeyReserver(nil, time.Minute, time.Hour, time.Second, nil); err == nil {
		t.Fatal("missing allocator")
	}
	client := &valkey.Client{}
	a, err := lease.NewValkeyBudgetAllocator(client, "tenant", "owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lease.NewValkeyReserver(a, time.Second, time.Minute, time.Second, nil); err == nil {
		t.Fatal("unsafe TTL")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	g := lease.LeaseGrant{ScopeID: "daily", LeaseID: "lease", Available: 10, ExpiresAt: time.Now().Add(time.Minute)}
	if err = a.Install(ctx, g); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err = a.RenewLease(ctx, g.ScopeID, g.LeaseID, g.ExpiresAt); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if n, readErr := a.ScopeAvailable(ctx, g.ScopeID, g.LeaseID); n != 0 || !errors.Is(readErr, context.Canceled) {
		t.Fatal(n, readErr)
	}
	if got, loadErr := a.LoadReservation(ctx, "id"); loadErr == nil || got.ID != "" {
		t.Fatal("cancelled lookup returned a reservation")
	}
}

func checkKeyedReversal(t *testing.T, h http.Handler, path string) {
	t.Helper()
	ctx := t.Context()
	submit := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(ctx, "POST", "/admin/v1/spend-ledger"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer secret")
		req.Header.Set("Idempotency-Key", "refund-1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	results := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { results <- submit(`{"amount_micros":500,"reason":"balance"}`) }()
	}
	a, b := <-results, <-results
	if a.Code != 201 || b.Code != 201 || a.Body.String() != b.Body.String() {
		t.Fatal(a, b)
	}
	for _, body := range []string{`{"amount_micros":499,"reason":"balance"}`, `{"amount_micros":500,"reason":"Balance"}`} {
		if w := submit(body); w.Code != 409 {
			t.Fatal(w.Code, w.Body)
		}
	}
	w := spendCall(ctx, h, "GET", "/audit", "", "Bearer secret")
	var rows []lease.SpendAuditEntry
	if json.Unmarshal(w.Body.Bytes(), &rows) != nil || len(rows) != 2 || rows[0].AmountMicros+rows[1].AmountMicros != -2500 {
		t.Fatal(w.Body)
	}
}
