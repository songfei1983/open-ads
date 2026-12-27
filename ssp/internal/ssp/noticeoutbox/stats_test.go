package noticeoutbox

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/observability"
)

type slowQueue struct {
	fakeQueue
	claims, reads atomic.Int32
	stopped       atomic.Bool
}

func (q *slowQueue) ClaimDue(context.Context, time.Time, int, time.Duration) ([]Item, error) {
	q.claims.Add(1)
	return nil, nil
}

func (q *slowQueue) Stats(ctx context.Context) (Stats, error) {
	if q.reads.Add(1) == 1 {
		return Stats{Pending: 7}, nil
	}
	<-ctx.Done()
	q.stopped.Store(true)
	return Stats{}, ctx.Err()
}

func TestStatsIndependentOfDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := new(slowQueue)
		s := Sender{Store: q, Metrics: new(observability.Metrics)}
		if _, err := s.Drain(t.Context()); err != nil || q.reads.Load() != 0 {
			t.Fatalf("Drain queried stats or failed: %v", err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() { s.Run(ctx, time.Second); close(done) }()
		time.Sleep(14 * time.Second)
		synctest.Wait()
		if q.reads.Load() != 2 || q.claims.Load() < 14 {
			t.Fatalf("reads=%d claims=%d", q.reads.Load(), q.claims.Load())
		}
		time.Sleep(7 * time.Second)
		w := httptest.NewRecorder()
		s.Metrics.Handler(w, httptest.NewRequestWithContext(ctx, "GET", "/", nil))
		for _, line := range []string{"notice_outbox_pending 7\n", "notice_outbox_stats_errors_total 1\n", "notice_outbox_stats_age_seconds 21.000\n"} {
			if !strings.Contains(w.Body.String(), line) {
				t.Errorf("missing %q", line)
			}
		}
		time.Sleep(10 * time.Second)
		q.stopped.Store(false)
		cancel()
		<-done
		if !q.stopped.Load() || q.reads.Load() != 3 {
			t.Fatal("Run did not join active stats query")
		}
	})
}
