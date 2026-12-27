package noticeoutbox

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

func TestNoticePersistenceCancellation(t *testing.T) {
	db, err := sql.Open("mysql", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	s, err := NewStore(db, "018f7a3b2c9d7e1fa3b4c5d6e7f89010")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	now := time.Now()
	item := Item{NoticeID: "notice", AttemptCount: 1}
	n, err := s.Enqueue(ctx, []Item{item}, now)
	var failure *enqueueError
	if n != 0 || !errors.Is(err, context.Canceled) || !errors.As(err, &failure) || failure.stage != "begin" {
		t.Fatalf("enqueue = %d, %v, want canceled begin", n, err)
	}
	if items, err := s.ClaimDue(ctx, now, 0, time.Minute); len(items) != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("claim = %v, %v", items, err)
	}
	for name, err := range map[string]error{
		"deliver": s.MarkDelivered(ctx, item, 204, now),
		"retry":   s.MarkRetry(ctx, item, 0, "timeout", now),
		"fail":    s.MarkFailed(ctx, item, 400, "bad_request"),
	} {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("%s = %v, want cancellation", name, err)
		}
	}
	if stats, err := s.Stats(ctx); stats != (Stats{}) || !errors.Is(err, context.Canceled) {
		t.Fatalf("stats = %+v, %v", stats, err)
	}
}

func TestNoticeBatchRollbackAndStaleCompletion(t *testing.T) {
	s := newTestNoticeStore(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	item := Item{NoticeID: "first", EndpointID: "ep", AuctionID: "auction", BidID: "bid", URLTemplate: "https://example.test/win", ReplaySafe: true}
	if n, err := s.Enqueue(ctx, []Item{item, {}}, now); n != 0 || err == nil {
		t.Fatalf("invalid batch = %d, %v", n, err)
	}
	if stats, err := s.Stats(ctx); err != nil || stats.Pending != 0 {
		t.Fatalf("partial batch persisted: %+v, %v", stats, err)
	}
	if n, err := s.Enqueue(ctx, []Item{item}, now); n != 1 || err != nil {
		t.Fatalf("retry = %d, %v", n, err)
	}
	old := claimNotice(t, s, now, item.NoticeID)
	later := now.Add(2 * time.Minute)
	current := claimNotice(t, s, later, item.NoticeID)
	if current.AttemptCount != old.AttemptCount+1 {
		t.Fatalf("attempts = %d then %d", old.AttemptCount, current.AttemptCount)
	}
	if err := s.MarkDelivered(ctx, old, 204, later); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkFailed(ctx, current, 400, "bad_request"); err != nil {
		t.Fatal(err)
	}
	if stats, err := s.Stats(ctx); err != nil || stats.Failed != 1 || stats.Pending != 0 {
		t.Fatalf("stale delivery displaced current failure: %+v, %v", stats, err)
	}
}

func claimNotice(t *testing.T, s *Store, at time.Time, id string) Item {
	t.Helper()
	items, err := s.ClaimDue(t.Context(), at, 1, time.Minute)
	if err != nil || len(items) != 1 || items[0].NoticeID != id {
		t.Fatalf("claim = %+v, %v", items, err)
	}
	return items[0]
}

func TestNoticeLeaseFenceAndReplay(t *testing.T) {
	s := newTestNoticeStore(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	item := Item{NoticeID: "fenced", EndpointID: "ep", AuctionID: "a", BidID: "b", URLTemplate: "https://example.test/win", ReplaySafe: true}
	enqueue := func() {
		t.Helper()
		if n, err := s.Enqueue(ctx, []Item{item}, now); err != nil || n != 1 {
			t.Fatalf("enqueue: %d %v", n, err)
		}
	}
	enqueue()
	old := claimNotice(t, s, now, item.NoticeID)
	expiry := now.Add(time.Minute)
	if rows, err := s.ClaimDue(ctx, expiry.Add(-time.Second), 1, time.Minute); err != nil || len(rows) != 0 {
		t.Fatalf("early claim: %+v %v", rows, err)
	}
	current := claimNotice(t, s, expiry, item.NoticeID)
	for _, err := range []error{s.MarkRetry(ctx, old, 503, "busy", now), s.MarkFailed(ctx, old, 400, "invalid"), s.MarkDelivered(ctx, current, 204, expiry), s.MarkDelivered(ctx, current, 200, now), s.MarkRetry(ctx, current, 503, "busy", now)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	item.URLTemplate = "https://example.test/changed"
	enqueue()
	var state, url string
	var count, code int
	err := s.db.QueryRowContext(ctx, `SELECT status,attempt_count,last_http_status,url_template FROM ssp_notice_outbox WHERE tenant_id=? AND notice_id=?`, s.Tenant(), item.NoticeID).Scan(&state, &count, &code, &url)
	if err != nil || state != "delivered" || count != 2 || code != 204 || url != old.URLTemplate {
		t.Fatalf("replay: %s %d %d %q %v", state, count, code, url, err)
	}
}

func TestNoticeInsertRollback(t *testing.T) {
	s := newTestNoticeStore(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	batch := []Item{{NoticeID: "valid"}, {NoticeID: strings.Repeat("x", 65)}}
	n, err := s.Enqueue(ctx, batch, now)
	var failure *enqueueError
	if n != 0 || !errors.As(err, &failure) || failure.stage != "insert" {
		t.Fatalf("oversized id: %d %v", n, err)
	}
	if stats, err := s.Stats(ctx); err != nil || stats.Pending != 0 {
		t.Fatalf("rollback: %+v %v", stats, err)
	}
	batch[1].NoticeID = "fixed"
	if n, err := s.Enqueue(ctx, batch, now); err != nil || n != 2 {
		t.Fatalf("retry: %d %v", n, err)
	}
	if stats, err := s.Stats(ctx); err != nil || stats.Pending != 2 {
		t.Fatalf("after retry: %+v %v", stats, err)
	}
}
