package noticeoutbox

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"os"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

func TestStoreLifecycleAgainstMariaDB(t *testing.T) {
	ctx := t.Context()
	store := newTestNoticeStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	items := []Item{
		{NoticeID: "notice-a", EndpointID: "endpoint-1", AuctionID: "auction-1", BidID: "bid-1",
			URLTemplate: "http://callback.example/win?price=${AUCTION_PRICE}", Reason: 0, PriceMicros: 1234567,
			ReplaySafe: true, SigningSecret: []byte("0123456789abcdef0123456789abcdef")},
		{NoticeID: "notice-b", EndpointID: "endpoint-2", AuctionID: "auction-1", BidID: "bid-2",
			URLTemplate: "http://callback.example/loss", Reason: 102, PriceMicros: 1000000},
	}
	if n, err := store.Enqueue(ctx, items, now); err != nil || n != 2 {
		t.Fatalf("enqueue: n=%d err=%v", n, err)
	}
	if stats, err := store.Stats(ctx); err != nil || stats.Pending != 2 || !stats.Oldest.Valid {
		t.Fatalf("stats after enqueue: %+v err=%v", stats, err)
	}
	byID := claimAfterExpiry(ctx, t, store, items, now)
	a, b := byID["notice-a"], byID["notice-b"]
	if !a.ReplaySafe || string(a.SigningSecret) != string(items[0].SigningSecret) {
		t.Fatal("notice-a signing metadata did not round-trip")
	}
	if err := store.MarkDelivered(ctx, a, 204, now); err != nil {
		t.Fatalf("mark delivered: %v", err)
	}
	if err := store.MarkRetry(ctx, b, 503, "http_503", now.Add(4*time.Second)); err != nil {
		t.Fatalf("mark retry: %v", err)
	}
	checkRetryFailure(ctx, t, store, now)
}

func newTestNoticeStore(t *testing.T) *Store {
	t.Helper()
	dsn := os.Getenv("SSP_MARIADB_TEST_DSN")
	if dsn == "" {
		t.Skip("SSP_MARIADB_TEST_DSN is not set")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx := context.Background()
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("ping database: %v", err)
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("random tenant: %v", err)
	}
	tenantID := hex.EncodeToString(raw)
	store, err := NewStore(db, tenantID)
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if _, err := db.ExecContext(cleanup, `DELETE FROM ssp_notice_outbox WHERE tenant_id = UNHEX(?)`, tenantID); err != nil {
			t.Logf("cleanup notice outbox: %v", err)
		}
	})
	return store
}

func claimAfterExpiry(ctx context.Context, t *testing.T, store *Store, items []Item, now time.Time) map[string]Item {
	t.Helper()
	claimed, err := store.ClaimDue(ctx, now.Add(time.Second), 10, time.Minute)
	if err != nil || len(claimed) != 2 {
		t.Fatalf("claim: count=%d err=%v", len(claimed), err)
	}
	// Re-enqueueing the same outcome must not reset status or attempt count.
	if _, err := store.Enqueue(ctx, items, now.Add(2*time.Second)); err != nil {
		t.Fatalf("enqueue duplicate: %v", err)
	}
	claimed, err = store.ClaimDue(ctx, now.Add(3*time.Second), 10, time.Minute)
	if err != nil || len(claimed) != 0 {
		t.Fatalf("claimed sending rows before lease: count=%d err=%v", len(claimed), err)
	}
	byID := map[string]Item{}
	for _, item := range claimed {
		byID[item.NoticeID] = item
	}
	// The first claim did not expose items until the second call returned them.
	first, err := store.ClaimDue(ctx, now.Add(2*time.Minute), 10, time.Minute)
	if err != nil || len(first) != 2 {
		t.Fatalf("reclaim after lease: count=%d err=%v", len(first), err)
	}
	for _, item := range first {
		byID[item.NoticeID] = item
		if item.AttemptCount != 1 {
			t.Fatalf("attempt count after reclaim = %d, want 1", item.AttemptCount)
		}
	}
	return byID
}

func checkRetryFailure(ctx context.Context, t *testing.T, store *Store, now time.Time) {
	t.Helper()
	retried, err := store.ClaimDue(ctx, now.Add(5*time.Second), 10, time.Minute)
	if err != nil || len(retried) != 1 || retried[0].NoticeID != "notice-b" || retried[0].AttemptCount != 2 {
		t.Fatalf("claim retry: count=%d err=%v", len(retried), err)
	}
	if err := store.MarkFailed(ctx, retried[0], 400, "http_400"); err != nil {
		t.Fatalf("mark failed: %v", err)
	}
	stats, err := store.Stats(ctx)
	if err != nil || stats.Pending != 0 || stats.Failed != 1 {
		t.Fatalf("final stats: %+v err=%v", stats, err)
	}
}
