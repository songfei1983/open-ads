package noticeoutbox

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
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

func enqueueNotices(t *testing.T, ctx context.Context, s *Store, at time.Time, ids ...string) {
	t.Helper()
	items := make([]Item, 0, len(ids))
	for _, id := range ids {
		items = append(items, Item{NoticeID: id, EndpointID: "ep", AuctionID: "auction", BidID: id, URLTemplate: "https://example.test/win"})
	}
	if _, err := s.Enqueue(ctx, items, at); err != nil {
		t.Fatal(err)
	}
}

func TestClaimGlobalOrderAndLockedRows(t *testing.T) {
	s := newTestNoticeStore(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	now := time.Now().UTC().Truncate(time.Second)
	claim := func(at time.Time, n int, want ...string) []Item {
		t.Helper()
		got, err := s.ClaimDue(ctx, at, n, time.Minute)
		if err != nil || len(got) != len(want) {
			t.Fatalf("claim: %+v, %v; want %v", got, err, want)
		}
		for i, id := range want {
			if got[i].NoticeID != id {
				t.Fatalf("index %d: got %s want %s", i, got[i].NoticeID, id)
			}
		}
		return got
	}
	enqueueNotices(t, ctx, s, now.Add(-time.Minute), "b", "d")
	old := claim(now.Add(-time.Minute), 2, "b", "d")
	enqueueNotices(t, ctx, s, now.Add(-time.Second), "z")
	enqueueNotices(t, ctx, s, now, "a", "c", "e")
	enqueueNotices(t, ctx, s, now.Add(time.Second), "future")
	// Hold an independent consumer's transaction open through the second claim.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer rollback(tx)
	locked, err := s.selectDue(ctx, tx, now, 1)
	if err != nil || len(locked) != 1 || locked[0].NoticeID != "z" {
		t.Fatalf("locked: %+v %v", locked, err)
	}
	// Both branch heads (z and b) are locked until the transaction ends.
	claim(now, 2, "a", "c")
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	got := claim(now, 3, "z", "b", "d")
	if got[1].AttemptCount != 1 || got[2].AttemptCount != 1 {
		t.Fatal("expired leases not recovered")
	}
	if err := s.MarkDelivered(ctx, old[0], 204, now); err != nil {
		t.Fatal(err)
	}
	claim(now, 3, "e")
	claim(now, 3)
	claim(now.Add(time.Second), 3, "future")
	enqueueNotices(t, ctx, s, now.Add(time.Minute), "aa", "bb")
	// A stale acknowledgment must not erase b. Tie-break across both ranges.
	claim(now.Add(time.Minute), 4, "a", "aa", "b", "bb")
	claim(now.Add(time.Minute), 4, "c", "d", "e", "z")
}

func TestConcurrentClaimsDoNotOverlap(t *testing.T) {
	s := newTestNoticeStore(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	now := time.Now().UTC().Truncate(time.Second)
	items := make([]Item, 64)
	for i := range items {
		id := hex.EncodeToString([]byte{byte(i)})
		items[i] = Item{NoticeID: id, EndpointID: "ep", AuctionID: "auction", BidID: id, URLTemplate: "https://example.test/notice"}
	}
	if _, err := s.Enqueue(ctx, items, now); err != nil {
		t.Fatal(err)
	}
	const workers = 4
	type result struct {
		rows []Item
		err  error
	}
	start := make(chan struct{})
	results := make(chan result, workers)
	for range workers {
		go func() {
			<-start
			rows, err := s.ClaimDue(ctx, now, len(items)/workers, time.Minute)
			results <- result{rows, err}
		}()
	}
	close(start)
	seen := make(map[string]bool)
	for range workers {
		r := <-results
		if r.err != nil || len(r.rows) != len(items)/workers {
			t.Errorf("claim got %d rows: %v", len(r.rows), r.err)
		}
		for _, item := range r.rows {
			if seen[item.NoticeID] {
				t.Errorf("duplicate claim %s", item.NoticeID)
			}
			seen[item.NoticeID] = true
		}
	}
	if len(seen) != len(items) {
		t.Fatalf("claimed %d distinct notices, want %d", len(seen), len(items))
	}
}

func TestStatsSkipsDeliveredHistory(t *testing.T) {
	s := newTestNoticeStore(t)
	ctx := t.Context()
	s.db.SetMaxOpenConns(1) // Keep session counters on one connection.
	now := time.Now().UTC().Truncate(time.Second)
	_, err := s.db.ExecContext(ctx, `INSERT INTO ssp_notice_outbox
 (tenant_id,notice_id,endpoint_id,auction_id,bid_id,url_template,reason,price_micros,replay_safe,status,next_attempt_at,created_at,updated_at)
 SELECT ?,seq,'ep','a','b','https://example.test',0,0,0,'delivered',?,?,? FROM seq_1_to_256`, s.tenant, now, now.Add(-time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	if stats, err := s.Stats(ctx); err != nil || stats != (Stats{}) {
		t.Fatalf("drained: %+v %v", stats, err)
	}
	enqueueNotices(t, ctx, s, now.Add(-time.Minute), "failed")
	enqueueNotices(t, ctx, s, now, "sending")
	enqueueNotices(t, ctx, s, now.Add(time.Second), "future")
	claimed, err := s.ClaimDue(ctx, now, 2, time.Minute)
	if err != nil || len(claimed) != 2 {
		t.Fatalf("claim: %+v %v", claimed, err)
	}
	if err := s.MarkFailed(ctx, claimed[0], 400, "terminal"); err != nil {
		t.Fatal(err)
	}
	reads := func() int64 {
		t.Helper()
		var count int64
		if err := s.db.QueryRowContext(ctx, `SELECT SUM(VARIABLE_VALUE) FROM information_schema.SESSION_STATUS WHERE VARIABLE_NAME IN ('HANDLER_READ_NEXT','HANDLER_READ_RND_NEXT')`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	before := reads()
	stats, err := s.Stats(ctx)
	if err != nil || stats.Pending != 2 || stats.Failed != 1 || !stats.Oldest.Valid || !stats.Oldest.Time.Equal(now) {
		t.Fatalf("mixed: %+v %v", stats, err)
	}
	if n := reads() - before; n >= 256 {
		t.Fatalf("Stats scanned delivered history: %d row reads", n)
	}
}

func TestEnqueuePoolDeadline(t *testing.T) {
	s := newTestNoticeStore(t)
	s.db.SetMaxOpenConns(1)
	conn, err := s.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = s.Enqueue(ctx, []Item{{NoticeID: "private-notice"}}, start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected pool deadline, got %v", err)
	}
	values := map[string]any{}
	for _, attr := range s.EnqueueFailure(ctx, err, time.Since(start)).Value.Group() {
		values[attr.Key] = attr.Value.Any()
	}
	if values["stage"] != "begin" || values["deadline_exceeded"] != true || values["pool_wait_total"] != int64(1) || values["pool_in_use"] != int64(1) {
		t.Fatalf("unexpected diagnostics: %v", values)
	}
}
