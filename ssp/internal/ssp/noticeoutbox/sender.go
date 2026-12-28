package noticeoutbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/songfei1983/open-ads/identity/requestauth"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/auction"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/observability"
)

const (
	noticeBatchSize   = 32
	noticeParallelism = 8
	noticeClaimLease  = time.Minute
)

// Queue is the persistence the Sender needs. *Store implements it.
type Queue interface {
	ClaimDue(ctx context.Context, now time.Time, limit int, lease time.Duration) ([]Item, error)
	MarkDelivered(ctx context.Context, item Item, httpStatus int, now time.Time) error
	MarkRetry(ctx context.Context, item Item, httpStatus int, errorClass string, next time.Time) error
	MarkFailed(ctx context.Context, item Item, httpStatus int, errorClass string) error
	Stats(ctx context.Context) (Stats, error)
}

// Sender delivers due win/loss notices. Unlike the old one-shot goroutine it
// retries only replay-safe notices, with a bounded backoff and attempt budget.
type Sender struct {
	Metrics     *observability.Metrics
	Store       Queue
	Client      *http.Client
	Logger      *slog.Logger
	Now         func() time.Time
	Timeout     time.Duration
	MaxAttempts uint32
	// SigningSecret is the global fallback when the endpoint-specific secret
	// was not captured in the queue item.
	SigningSecret []byte
}

func (s *Sender) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Sender) maxAttempts() int {
	if s.MaxAttempts == 0 {
		return 8
	}
	return int(s.MaxAttempts)
}

func (s *Sender) timeout() time.Duration {
	if s.Timeout <= 0 {
		return 300 * time.Millisecond
	}
	return s.Timeout
}

// Drain claims and delivers one batch, returning how many notices received 2xx.
func (s *Sender) Drain(ctx context.Context) (int, error) {
	sent, _, err := s.drain(ctx)
	return sent, err
}

func (s *Sender) drain(ctx context.Context) (sent, claimed int, err error) {
	if s.Store == nil {
		return 0, 0, errors.New("notice outbox store is not configured")
	}
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	items, err := s.Store.ClaimDue(ctx, s.now(), noticeBatchSize, noticeClaimLease)
	if err != nil || len(items) == 0 {
		return 0, 0, err
	}

	batchCtx, cancel := context.WithTimeout(ctx, noticeClaimLease/2)
	defer cancel()
	var completed, next atomic.Int32
	var workers sync.WaitGroup
	for range min(noticeParallelism, len(items)) {
		workers.Go(func() {
			for batchCtx.Err() == nil {
				i := int(next.Add(1) - 1)
				if i >= len(items) {
					return
				}
				if items[i].AttemptCount >= s.maxAttempts() {
					// A crashed worker already consumed the retry budget.
					s.markFailed(batchCtx, items[i], 0, "retry_budget_exhausted")
					continue
				}
				if s.deliver(batchCtx, items[i]) {
					completed.Add(1)
				}
			}
		})
	}
	workers.Wait()
	return int(completed.Load()), len(items), nil
}

// Wait after each query so a slow scan cannot trigger back-to-back scans.
func (s *Sender) refreshStats(ctx context.Context) {
	for ctx.Err() == nil {
		started := time.Now()
		query, cancel := context.WithTimeout(ctx, 10*time.Second)
		stats, err := s.Store.Stats(query)
		if err == nil {
			err = query.Err()
		}
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			s.Metrics.ObserveNoticeStatsError()
			if s.Logger != nil {
				s.Logger.Warn("notice outbox stats failed", "error_class", errorClass(err, 0))
			}
		} else {
			var oldest time.Duration
			if stats.Oldest.Valid {
				oldest = s.now().Sub(stats.Oldest.Time)
			}
			s.Metrics.SetNoticeStats(stats.Pending, stats.Failed, oldest, started)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}
}

func (s *Sender) deliver(ctx context.Context, item Item) bool {
	status, sendErr := s.send(ctx, item)
	if ctx.Err() != nil {
		// Shutdown must not consume the attempt budget or write with a
		// canceled context. The lease expires and another worker reclaims it.
		return false
	}
	ok := sendErr == nil && status >= 200 && status < 300
	if ok {
		if s.Metrics != nil {
			s.Metrics.ObserveNotice(true)
		}
		if err := s.Store.MarkDelivered(ctx, item, status, s.now()); err != nil {
			s.logWarn("failed to mark notice delivered", item.NoticeID, "http_status", status)
		}
		return true
	}
	if s.Metrics != nil {
		s.Metrics.ObserveNotice(false)
	}
	return s.handleFailure(ctx, item, status, sendErr)
}

func (s *Sender) handleFailure(ctx context.Context, item Item, status int, sendErr error) bool {
	class := errorClass(sendErr, status)
	retryable := sendErr != nil || status == http.StatusTooManyRequests || status >= 500
	if !retryable {
		s.markFailed(ctx, item, status, class)
		return false
	}
	if !item.ReplaySafe || item.AttemptCount >= s.maxAttempts()-1 {
		if !item.ReplaySafe {
			class = "not_replay_safe"
		} else if class == "" {
			class = "retry_budget_exhausted"
		}
		s.markFailed(ctx, item, status, class)
		return false
	}
	next := s.now().Add(noticeBackoff(item.AttemptCount))
	if err := s.Store.MarkRetry(ctx, item, status, class, next); err != nil {
		s.logWarn("failed to reschedule notice", item.NoticeID, "http_status", status)
	}
	if s.Metrics != nil {
		s.Metrics.ObserveNoticeRetry()
	}
	return false
}

func (s *Sender) markFailed(ctx context.Context, item Item, status int, class string) {
	if err := s.Store.MarkFailed(ctx, item, status, class); err != nil {
		s.logWarn("failed to mark notice failed", item.NoticeID, "http_status", status)
	}
}

func (s *Sender) logWarn(message, noticeID string, attrs ...any) {
	if s.Logger == nil {
		return
	}
	args := make([]any, 0, 2+len(attrs))
	args = append(args, "notice_id", noticeID)
	args = append(args, attrs...)
	s.Logger.Warn(message, args...)
}

// Run drains due work without waiting between batches. interval only bounds
// idle and failed claim attempts, not delivery throughput.
func (s *Sender) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Second
	}
	var background sync.WaitGroup
	if s.Metrics != nil && s.Store != nil {
		background.Go(func() { s.refreshStats(ctx) })
		defer background.Wait()
	}
	delay := interval
	for ctx.Err() == nil {
		_, claimed, err := s.drain(ctx)
		if err != nil && ctx.Err() == nil && s.Logger != nil {
			s.Logger.Warn("notice outbox drain failed", "error_class", errorClass(err, 0))
		}
		if claimed > 0 {
			delay = min(interval, 25*time.Millisecond)
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
			delay = min(interval, 2*delay)
		}
	}
}

func (s *Sender) send(ctx context.Context, item Item) (int, error) {
	if s.Client == nil {
		return 0, errors.New("notice outbox client is not configured")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, expandURL(item.URLTemplate, item), nil)
	if err != nil {
		return 0, err
	}
	request.Header.Set("X-Notice-ID", item.NoticeID)
	request.Header.Set("Accept", "application/json")
	secret := item.SigningSecret
	if len(secret) == 0 {
		secret = s.SigningSecret
	}
	if len(secret) > 0 {
		if err := requestauth.SignRequest(request, nil, secret, s.now()); err != nil {
			return 0, err
		}
	}
	callCtx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	client := s.Client
	if client.CheckRedirect == nil {
		clone := *client
		clone.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
		client = &clone
	}
	response, err := client.Do(request.WithContext(callCtx))
	if err != nil {
		return 0, err
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			slog.DebugContext(ctx, "close callback response", "status", response.StatusCode)
		}
	}()
	// Delivery is determined by HTTP status. A failed drain only affects reuse.
	if _, err := io.Copy(io.Discard, io.LimitReader(response.Body, 4<<10)); err != nil {
		slog.DebugContext(ctx, "drain callback response", "status", response.StatusCode)
	}
	return response.StatusCode, nil
}

func expandURL(raw string, item Item) string {
	expanded := strings.ReplaceAll(raw, "${AUCTION_PRICE}", auction.FormatCPMMicros(item.PriceMicros))
	return strings.ReplaceAll(expanded, "${AUCTION_LOSS}", strconv.Itoa(item.Reason))
}

func noticeBackoff(attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	if attempt > 8 {
		attempt = 8
	}
	return time.Duration(1<<attempt) * time.Second
}

func errorClass(err error, status int) string {
	if err != nil {
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			return "deadline_exceeded"
		case errors.Is(err, context.Canceled):
			return "canceled"
		default:
			return "transport_error"
		}
	}
	if status > 0 {
		return fmt.Sprintf("http_%d", status)
	}
	return "unknown"
}
