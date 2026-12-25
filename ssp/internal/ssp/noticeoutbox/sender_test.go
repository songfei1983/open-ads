package noticeoutbox

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/requestauth"
)

type fakeQueue struct {
	mu        sync.Mutex
	due       []Item
	delivered []Item
	retried   []Item
	failed    []Item
	retryNext []time.Time
}

func (f *fakeQueue) ClaimDue(context.Context, time.Time, int, time.Duration) ([]Item, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	items := append([]Item(nil), f.due...)
	f.due = nil
	return items, nil
}

func (f *fakeQueue) MarkDelivered(_ context.Context, item Item, _ int, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.delivered = append(f.delivered, item)
	return nil
}

func (f *fakeQueue) MarkRetry(_ context.Context, item Item, _ int, _ string, next time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retried = append(f.retried, item)
	f.retryNext = append(f.retryNext, next)
	return nil
}

func (f *fakeQueue) MarkFailed(_ context.Context, item Item, _ int, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed = append(f.failed, item)
	return nil
}

func (f *fakeQueue) Stats(context.Context) (Stats, error) { return Stats{}, nil }

func (f *fakeQueue) setDue(items ...Item) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.due = append(f.due, items...)
}

func (f *fakeQueue) counts() (delivered, retried, failed int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.delivered), len(f.retried), len(f.failed)
}

func TestSenderRetriesReplaySafeNoticeThenDelivers(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(http.StatusNoContent)
		case "/retry":
			if attempts.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	queue := &fakeQueue{}
	queue.setDue(
		Item{NoticeID: "ok", URLTemplate: server.URL + "/ok", ReplaySafe: true},
		Item{NoticeID: "retry", URLTemplate: server.URL + "/retry", ReplaySafe: true},
	)
	sender := &Sender{Store: queue, Client: server.Client(), Now: func() time.Time { return now }}

	sent, err := sender.Drain(context.Background())
	if err != nil || sent != 1 {
		t.Fatalf("first drain: sent=%d err=%v", sent, err)
	}
	delivered, retried, failed := queue.counts()
	if delivered != 1 || retried != 1 || failed != 0 {
		t.Fatalf("after first drain: delivered=%d retried=%d failed=%d", delivered, retried, failed)
	}
	queue.mu.Lock()
	next := queue.retryNext[0]
	queue.mu.Unlock()
	if !next.Equal(now.Add(time.Second)) {
		t.Fatalf("retry next = %v, want %v", next, now.Add(time.Second))
	}

	queue.setDue(Item{NoticeID: "retry", URLTemplate: server.URL + "/retry", ReplaySafe: true, AttemptCount: 1})
	sent, err = sender.Drain(context.Background())
	if err != nil || sent != 1 {
		t.Fatalf("second drain: sent=%d err=%v", sent, err)
	}
	delivered, retried, failed = queue.counts()
	if delivered != 2 || retried != 1 || failed != 0 {
		t.Fatalf("after second drain: delivered=%d retried=%d failed=%d", delivered, retried, failed)
	}
}

func TestSenderDoesNotRetryUnsafeOrExhaustedNotices(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	queue := &fakeQueue{}
	queue.setDue(
		Item{NoticeID: "unsafe", URLTemplate: server.URL, ReplaySafe: false},
		Item{NoticeID: "exhausted", URLTemplate: server.URL, ReplaySafe: true, AttemptCount: 7},
		Item{NoticeID: "retry", URLTemplate: server.URL, ReplaySafe: true},
	)
	sender := &Sender{Store: queue, Client: server.Client()}
	sent, err := sender.Drain(context.Background())
	if err != nil || sent != 0 {
		t.Fatalf("drain: sent=%d err=%v", sent, err)
	}
	delivered, retried, failed := queue.counts()
	if delivered != 0 || retried != 1 || failed != 2 {
		t.Fatalf("delivered=%d retried=%d failed=%d", delivered, retried, failed)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("HTTP attempts = %d, want 3", got)
	}
}

func TestSenderFailsNonRetryableResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()
	queue := &fakeQueue{}
	queue.setDue(Item{NoticeID: "bad", URLTemplate: server.URL, ReplaySafe: true})
	sender := &Sender{Store: queue, Client: server.Client()}
	if sent, err := sender.Drain(context.Background()); err != nil || sent != 0 {
		t.Fatalf("drain: sent=%d err=%v", sent, err)
	}
	if _, retried, failed := queue.counts(); retried != 0 || failed != 1 {
		t.Fatalf("retried=%d failed=%d", retried, failed)
	}
}

func TestSenderExpandsMacrosAndSignsWithEndpointSecret(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	secret := []byte("0123456789abcdef0123456789abcdef")
	var gotPrice, gotLoss, gotNotice string
	var gotVerified atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPrice = r.URL.Query().Get("price")
		gotLoss = r.URL.Query().Get("loss")
		gotNotice = r.Header.Get("X-Notice-ID")
		_, err := requestauth.Verify(r, nil, secret, now, time.Minute)
		gotVerified.Store(err == nil)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	queue := &fakeQueue{}
	queue.setDue(Item{NoticeID: "notice-1", URLTemplate: server.URL + "/cb?price=${AUCTION_PRICE}&loss=${AUCTION_LOSS}",
		ReplaySafe: true, PriceMicros: 1230000, Reason: 102, SigningSecret: secret})
	sender := &Sender{Store: queue, Client: server.Client(), Now: func() time.Time { return now }}
	if sent, err := sender.Drain(context.Background()); err != nil || sent != 1 {
		t.Fatalf("drain: sent=%d err=%v", sent, err)
	}
	if gotPrice != "1.230000" || gotLoss != "102" {
		t.Fatalf("macros price=%q loss=%q", gotPrice, gotLoss)
	}
	if gotNotice != "notice-1" {
		t.Fatalf("X-Notice-ID = %q", gotNotice)
	}
	if !gotVerified.Load() {
		t.Fatal("notice request signature did not verify")
	}
}

func TestSenderTransportErrorRetriesReplaySafeNotice(t *testing.T) {
	queue := &fakeQueue{}
	queue.setDue(Item{NoticeID: "transport", URLTemplate: "http://127.0.0.1:1/unreachable", ReplaySafe: true})
	sender := &Sender{Store: queue, Client: &http.Client{Timeout: 100 * time.Millisecond}}
	if sent, err := sender.Drain(context.Background()); err != nil || sent != 0 {
		t.Fatalf("drain: sent=%d err=%v", sent, err)
	}
	if _, retried, failed := queue.counts(); retried != 1 || failed != 0 {
		t.Fatalf("retried=%d failed=%d", retried, failed)
	}
}

func TestNoticeBackoffIsBounded(t *testing.T) {
	if noticeBackoff(0) != time.Second || noticeBackoff(8) != 256*time.Second || noticeBackoff(100) != 256*time.Second {
		t.Fatalf("unexpected backoff: %v %v %v", noticeBackoff(0), noticeBackoff(8), noticeBackoff(100))
	}
}

func TestErrorClassNeverLeaksURL(t *testing.T) {
	class := errorClass(errors.New("http://secret.example/cb?price=1"), 0)
	if strings.Contains(class, "secret") || !regexp.MustCompile(`^[a-z_]+$`).MatchString(class) {
		t.Fatalf("unsafe error class %q", class)
	}
}
