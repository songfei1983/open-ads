package noticeoutbox

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// Store persists ADX -> DSP win/loss notices. A notice is keyed by
// NoticeID, which is derived from auction, endpoint, bid and loss reason,
// so enqueueing the same outcome again is idempotent.
type Store struct {
	db     *sql.DB
	tenant []byte
}

// NewStore validates that tenantID is a 32-character UUID.
func NewStore(db *sql.DB, tenantID string) (*Store, error) {
	tenant, err := hex.DecodeString(tenantID)
	if err != nil || len(tenant) != 16 {
		return nil, fmt.Errorf("notice outbox tenant_id must be a 32-hex UUID")
	}
	return &Store{db: db, tenant: tenant}, nil
}

// Tenant returns the BINARY(16) tenant key used by the store.
func (s *Store) Tenant() []byte { return append([]byte(nil), s.tenant...) }

// Item is one claimed or queued notice. URLTemplate is expanded only when
// sending, so the bearer reservation reference is not duplicated in logs.
type Item struct {
	NoticeID      string
	EndpointID    string
	AuctionID     string
	BidID         string
	URLTemplate   string
	Reason        int
	PriceMicros   int64
	ReplaySafe    bool
	SigningSecret []byte
	AttemptCount  int
}

// Stats is a small snapshot used by the queue gauges.
type Stats struct {
	Pending int64
	Failed  int64
	Oldest  sql.NullTime
}

type enqueueError struct {
	stage string
	err   error
}

func (e *enqueueError) Error() string { return e.err.Error() }
func (e *enqueueError) Unwrap() error { return e.err }

// EnqueueFailure reports only safe metadata. Pool counters are process-wide,
// not a measurement of the failing request's connection wait.
func (s *Store) EnqueueFailure(ctx context.Context, err error, elapsed time.Duration) slog.Attr {
	stage := "validation"
	var failure *enqueueError
	if errors.As(err, &failure) {
		stage = failure.stage
	}
	pool := s.db.Stats()
	return slog.Group("enqueue",
		"stage", stage, "elapsed_us", elapsed.Microseconds(),
		"deadline_exceeded", errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded),
		"pool_in_use", pool.InUse, "pool_max", pool.MaxOpenConnections,
		"pool_wait_total", pool.WaitCount, "pool_wait_us_total", pool.WaitDuration.Microseconds())
}

// Enqueue inserts a whole outcome's notice set in one transaction. Existing
// rows win, including their attempt count / status, so a redelivered auction
// cannot reset a retry budget.
func (s *Store) Enqueue(ctx context.Context, items []Item, now time.Time) (int, error) {
	if len(items) == 0 {
		return 0, nil
	}
	now = now.UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, &enqueueError{"begin", fmt.Errorf("begin notice enqueue: %w", err)}
	}
	defer rollback(tx)
	for _, item := range items {
		if item.NoticeID == "" {
			return 0, fmt.Errorf("enqueue notice with empty notice_id")
		}
		var secret any
		if len(item.SigningSecret) > 0 {
			secret = item.SigningSecret
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO ssp_notice_outbox
			(tenant_id, notice_id, endpoint_id, auction_id, bid_id, url_template, reason,
			 price_micros, replay_safe, signing_secret, status, attempt_count,
			 next_attempt_at, created_at, updated_at, last_http_status, last_error_class)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending', 0, ?, ?, ?, NULL, NULL)
			ON DUPLICATE KEY UPDATE notice_id = VALUES(notice_id)`,
			s.tenant, item.NoticeID, item.EndpointID, item.AuctionID, item.BidID,
			item.URLTemplate, item.Reason, item.PriceMicros, item.ReplaySafe, secret,
			now, now, now)
		if err != nil {
			return 0, &enqueueError{"insert", fmt.Errorf("insert notice outbox row: %w", err)}
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, &enqueueError{"commit", fmt.Errorf("commit notice enqueue: %w", err)}
	}
	return len(items), nil
}

// ClaimDue takes ownership of pending (or lease-expired sending) notices.
// Use a per-row UPDATE after the SKIP LOCKED SELECT, matching the billable
// outbox so MariaDB does not wait on rows the SELECT skipped.
func (s *Store) ClaimDue(ctx context.Context, now time.Time, limit int, lease time.Duration) ([]Item, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, fmt.Errorf("begin notice claim: %w", err)
	}
	defer rollback(tx)
	items, err := s.selectDue(ctx, tx, now, limit)
	if err != nil {
		return nil, err
	}

	attemptAt := now.UTC().Add(lease)
	for i := range items {
		result, err := tx.ExecContext(ctx, `UPDATE ssp_notice_outbox
			SET status = 'sending', attempt_count = attempt_count + 1, next_attempt_at = ?, updated_at = ?
			WHERE tenant_id = ? AND notice_id = ?`,
			attemptAt, now.UTC(), s.tenant, items[i].NoticeID)
		if err != nil {
			return nil, fmt.Errorf("claim notice %s: %w", items[i].NoticeID, err)
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return nil, fmt.Errorf("count claimed notice %s: %w", items[i].NoticeID, err)
		}
		if changed != 1 {
			return nil, fmt.Errorf("claimed %d notice rows, expected 1", changed)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit notice claim: %w", err)
	}
	return items, nil
}

// MarkDelivered records a 2xx response. The attempt-count predicate makes
// concurrent or late workers harmless.
func (s *Store) MarkDelivered(ctx context.Context, item Item, httpStatus int, now time.Time) error {
	return s.mutate(ctx, `UPDATE ssp_notice_outbox
		SET status = 'delivered', last_http_status = ?, last_error_class = NULL, updated_at = ?
		WHERE tenant_id = ? AND notice_id = ? AND status = 'sending' AND attempt_count = ?`,
		item, nullableStatus(httpStatus), now.UTC())
}

// MarkRetry returns a replay-safe notice to pending with the given next due time.
func (s *Store) MarkRetry(ctx context.Context, item Item, httpStatus int, errorClass string, next time.Time) error {
	return s.mutate(ctx, `UPDATE ssp_notice_outbox
		SET status = 'pending', last_http_status = ?, last_error_class = ?, next_attempt_at = ?, updated_at = ?
		WHERE tenant_id = ? AND notice_id = ? AND status = 'sending' AND attempt_count = ?`,
		item, nullableStatus(httpStatus), nullableText(errorClass), next.UTC(), time.Now().UTC())
}

// MarkFailed parks a notice permanently after a non-retryable response or
// retry-budget exhaustion. It remains queryable in the table for operators.
func (s *Store) MarkFailed(ctx context.Context, item Item, httpStatus int, errorClass string) error {
	return s.mutate(ctx, `UPDATE ssp_notice_outbox
		SET status = 'failed', last_http_status = ?, last_error_class = ?, updated_at = ?
		WHERE tenant_id = ? AND notice_id = ? AND status = 'sending' AND attempt_count = ?`,
		item, nullableStatus(httpStatus), nullableText(errorClass), time.Now().UTC())
}

// Stats returns the current pending backlog and terminal failure count.
func (s *Store) Stats(ctx context.Context) (Stats, error) {
	var stats Stats
	err := s.db.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(CASE WHEN status IN ('pending', 'sending') THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END), 0),
		MIN(CASE WHEN status IN ('pending', 'sending') THEN created_at END)
		FROM ssp_notice_outbox FORCE INDEX (idx_notice_outbox_due)
		WHERE tenant_id = ? AND status IN ('pending','sending','failed')`, s.tenant).Scan(&stats.Pending, &stats.Failed, &stats.Oldest)
	if err != nil {
		return Stats{}, fmt.Errorf("notice outbox stats: %w", err)
	}
	return stats, nil
}

func (s *Store) mutate(ctx context.Context, query string, item Item, args ...any) error {
	args = append(args, s.tenant, item.NoticeID, item.AttemptCount+1)
	if _, err := s.db.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("mutate notice outbox: %w", err)
	}
	return nil
}

func nullableStatus(code int) any {
	if code == 0 {
		return nil
	}
	return code
}

func nullableText(text string) any {
	if text == "" {
		return nil
	}
	return text
}

func rollback(tx *sql.Tx) {
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		slog.Error("roll back transaction", "error", err)
	}
}

func (s *Store) selectDue(ctx context.Context, tx *sql.Tx, now time.Time, limit int) ([]Item, error) {
	// Each status is one ordered index range. Only the first limit unlocked
	// rows in each range can enter the global top limit. Keep the final sort
	// in MariaDB so ties use the same collation as the primary key.
	const branch = `(SELECT next_attempt_at, notice_id, endpoint_id, auction_id, bid_id, url_template,
		reason, price_micros, replay_safe, signing_secret, attempt_count
		FROM ssp_notice_outbox
		WHERE tenant_id = ? AND status = ? AND next_attempt_at <= ?
		ORDER BY next_attempt_at, notice_id LIMIT ? FOR UPDATE SKIP LOCKED)`
	const query = `SELECT notice_id, endpoint_id, auction_id, bid_id, url_template,
		reason, price_micros, replay_safe, signing_secret, attempt_count
		FROM (` + branch + ` UNION ALL ` + branch + `) AS due
		ORDER BY next_attempt_at, notice_id LIMIT ?`
	rows, err := tx.QueryContext(ctx, query,
		s.tenant, "pending", now.UTC(), limit, s.tenant, "sending", now.UTC(), limit, limit)
	if err != nil {
		return nil, fmt.Errorf("select due notices: %w", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("close due rows", "error", err)
		}
	}()
	items := make([]Item, 0, limit)
	for rows.Next() {
		var item Item
		var replay int
		var secret []byte
		if err := rows.Scan(&item.NoticeID, &item.EndpointID, &item.AuctionID, &item.BidID,
			&item.URLTemplate, &item.Reason, &item.PriceMicros, &replay, &secret,
			&item.AttemptCount); err != nil {
			return nil, fmt.Errorf("scan due notice: %w", err)
		}
		item.ReplaySafe = replay != 0
		if len(secret) > 0 {
			item.SigningSecret = append([]byte(nil), secret...)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}
