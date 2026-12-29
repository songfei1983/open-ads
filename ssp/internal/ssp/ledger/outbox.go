package ledger

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/songfei1983/open-ads/identity/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/songfei1983/open-ads/identity/requestauth"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/observability"
)

// Outbox statuses.
const (
	OutboxPending     = "pending"
	OutboxSending     = "sending"
	OutboxDelivered   = "delivered"
	OutboxQuarantined = "quarantined"
	OutboxRejected    = "rejected"
)

// OutboxItem is one due billable notice.
type OutboxItem struct {
	EventID        string
	SourceEventKey string
	DSPID          string
	AuctionID      string
	BidID          string
	ImpID          string
	ReservationRef string
	BURLTarget     string
	AmountMicros   int64
	Currency       string
	OccurredAt     time.Time
	AttemptCount   uint32
}

// OutboxView is the operator-facing projection.
type OutboxView struct {
	EventID        string `json:"event_id"`
	SourceEventKey string `json:"source_event_key"`
	DSPID          string `json:"dsp_id"`
	AuctionID      string `json:"auction_id"`
	BidID          string `json:"bid_id"`
	ImpID          string `json:"imp_id"`
	AmountMicros   int64  `json:"amount_micros"`
	Currency       string `json:"currency"`
	Status         string `json:"status"`
	AttemptCount   uint32 `json:"attempt_count"`
	NextAttemptAt  string `json:"next_attempt_at"`
	LastHTTPStatus int    `json:"last_http_status,omitempty"`
	LastError      string `json:"last_error,omitempty"`
	TargetHost     string `json:"target_host"`
	ResolvedAt     string `json:"resolved_at,omitempty"`
	ResolutionText string `json:"resolution_reason,omitempty"`
}

// ClaimDue reserves up to limit due outbox rows for this sender. Claimed rows
// are marked "sending" and re-eligible after the lease, so a crashed sender
// cannot strand them.
func (s *Store) ClaimDue(ctx context.Context, now time.Time, limit int, lease time.Duration) ([]OutboxItem, error) {
	return s.claimDue(ctx, now, limit, lease, nil)
}

func (s *Store) claimDue(ctx context.Context, now time.Time, limit int, lease time.Duration, scope []any) ([]OutboxItem, error) {
	ctx, finish := telemetry.Stage(ctx, "storage", "mariadb.outbox.claim")
	defer finish()
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, fmt.Errorf("begin outbox claim: %w", err)
	}
	defer rollback(tx)

	items, eventIDs, err := s.selectDue(ctx, tx, now, limit, scope)
	if err != nil {
		return nil, err
	}

	// The locking read selected the exact IDs owned by this transaction.
	// Claim them one by one on the primary key. MariaDB 13.1 no longer skips
	// unselected rows locked by another transaction when a bulk UPDATE with an
	// IN list scans the primary key, so the single-statement form waits on a
	// row the SELECT already skipped.
	attemptAt := now.UTC().Add(lease)
	for i, item := range items {
		result, err := tx.ExecContext(ctx, `UPDATE ssp_billable_outbox
			SET status = 'sending', attempt_count = attempt_count + 1, next_attempt_at = ?
			WHERE tenant_id = ? AND event_id = ?`, attemptAt, s.tenant, eventIDs[i])
		if err != nil {
			return nil, fmt.Errorf("claim outbox row %s: %w", item.EventID, err)
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return nil, fmt.Errorf("count claimed outbox rows: %w", err)
		}
		if changed != 1 {
			return nil, fmt.Errorf("claimed %d outbox rows, expected 1", changed)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit outbox claim: %w", err)
	}
	return items, nil
}

// MarkDelivered records a confirmed DSP settlement.
func (s *Store) MarkDelivered(ctx context.Context, item OutboxItem, httpStatus int) error {
	return s.mutateOutbox(ctx, item, `UPDATE ssp_billable_outbox
		SET status = 'delivered', published_at = ?, last_http_status = ?, last_error_sanitized = NULL
		WHERE tenant_id = ? AND event_id = ? AND status = 'sending' AND attempt_count = ? AND published_at IS NULL`, time.Now().UTC(), httpStatus, s.tenant)
}

// MarkRetry schedules another attempt with a bounded backoff.
func (s *Store) MarkRetry(ctx context.Context, item OutboxItem, httpStatus int, sanitized string, next time.Time) error {
	return s.mutateOutbox(ctx, item, `UPDATE ssp_billable_outbox
		SET status = 'pending', last_http_status = ?, last_error_sanitized = ?, next_attempt_at = ?
		WHERE tenant_id = ? AND event_id = ? AND status = 'sending' AND attempt_count = ? AND published_at IS NULL`, httpStatus, sanitized, next.UTC(), s.tenant)
}

// MarkQuarantined parks a row for operator disposition.
func (s *Store) MarkQuarantined(ctx context.Context, item OutboxItem, httpStatus int, sanitized string) error {
	return s.mutateOutbox(ctx, item, `UPDATE ssp_billable_outbox
		SET status = 'quarantined', last_http_status = ?, last_error_sanitized = ?
		WHERE tenant_id = ? AND event_id = ? AND status = 'sending' AND attempt_count = ? AND published_at IS NULL`, httpStatus, sanitized, s.tenant)
}

// ListOutbox returns outbox rows, optionally filtered by status.
func (s *Store) ListOutbox(ctx context.Context, status string, limit int) ([]OutboxView, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	query := `SELECT event_id, source_event_key, dsp_id, auction_id, bid_id, imp_id, amount_micros,
		currency, status, attempt_count, next_attempt_at, COALESCE(last_http_status, 0),
		COALESCE(last_error_sanitized, ''), burl_target_url, resolved_at, resolution_reason
		FROM ssp_billable_outbox WHERE tenant_id = ?`
	args := []any{s.tenant}
	if status != "" {
		query += " AND status = ?"
		args = append(args, status)
	}
	query += " ORDER BY next_attempt_at DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list billable outbox: %w", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("close query rows", "error", err)
		}
	}()

	items := []OutboxView{}
	for rows.Next() {
		var view OutboxView
		var eventID, sourceKey, dspID []byte
		var nextAttempt time.Time
		var resolvedAt sql.NullTime
		var resolutionReason sql.NullString
		var target string
		if err := rows.Scan(&eventID, &sourceKey, &dspID, &view.AuctionID, &view.BidID, &view.ImpID,
			&view.AmountMicros, &view.Currency, &view.Status, &view.AttemptCount, &nextAttempt,
			&view.LastHTTPStatus, &view.LastError, &target, &resolvedAt, &resolutionReason); err != nil {
			return nil, fmt.Errorf("scan billable outbox: %w", err)
		}
		view.EventID = hex.EncodeToString(eventID)
		view.SourceEventKey = hex.EncodeToString(sourceKey)
		view.DSPID = hex.EncodeToString(dspID)
		view.NextAttemptAt = nextAttempt.UTC().Format(time.RFC3339)
		view.TargetHost = targetHost(target)
		if resolvedAt.Valid {
			view.ResolvedAt = resolvedAt.Time.UTC().Format(time.RFC3339)
		}
		view.ResolutionText = resolutionReason.String
		items = append(items, view)
	}
	return items, rows.Err()
}

// ResolveOutbox applies an operator decision to a quarantined row.
func (s *Store) ResolveOutbox(ctx context.Context, eventID string, accept bool, reason string) error {
	eventBytes, ok := encodeID(eventID)
	if !ok {
		return fmt.Errorf("%w: event_id must be a 32-hex UUID", ErrEntryNotFound)
	}
	if reason == "" {
		return fmt.Errorf("resolution reason is required")
	}
	status := OutboxRejected
	var published any
	if accept {
		status = OutboxDelivered
		published = time.Now().UTC()
	}
	result, err := s.db.ExecContext(ctx, `UPDATE ssp_billable_outbox
		SET status = ?, resolved_at = ?, resolution_reason = ?, published_at = COALESCE(?, published_at)
		WHERE tenant_id = ? AND event_id = ? AND status = 'quarantined'`,
		status, time.Now().UTC(), reason, published, s.tenant, eventBytes)
	if err != nil {
		return fmt.Errorf("resolve billable outbox: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		slog.WarnContext(ctx, "count resolved outbox rows", "error", err)
	}
	if affected == 0 {
		return ErrEntryNotFound
	}
	return nil
}

func (s *Store) mutateOutbox(ctx context.Context, item OutboxItem, query string, args ...any) error {
	eventBytes, ok := encodeID(item.EventID)
	if !ok {
		return fmt.Errorf("event_id must be a 32-hex UUID")
	}
	// ClaimDue increments the stored count after reading the item.
	args = append(args, eventBytes, item.AttemptCount+1)
	if _, err := s.db.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("update billable outbox: %w", err)
	}
	return nil
}

// OutboxStore is the persistence the sender needs. *Store implements it.
type OutboxStore interface {
	ClaimDue(ctx context.Context, now time.Time, limit int, lease time.Duration) ([]OutboxItem, error)
	MarkDelivered(ctx context.Context, item OutboxItem, httpStatus int) error
	MarkRetry(ctx context.Context, item OutboxItem, httpStatus int, sanitized string, next time.Time) error
	MarkQuarantined(ctx context.Context, item OutboxItem, httpStatus int, sanitized string) error
}

// Sender delivers due billable notices to the DSP callback.
type Sender struct {
	Metrics     *observability.Metrics
	Store       OutboxStore
	Client      *http.Client
	Logger      *slog.Logger
	Now         func() time.Time
	MaxAttempts uint32
	// SigningSecret enables the v1 request signature on billable callbacks.
	SigningSecret []byte
}

const (
	outboxBatchSize   = 32
	outboxParallelism = 8
	outboxClaimLease  = time.Minute
)

// Drain claims and delivers one batch, returning how many notices received 2xx.
func (s *Sender) Drain(ctx context.Context) (int, error) {
	sent, _, err := s.drain(ctx)
	return sent, err
}

func (s *Sender) drain(ctx context.Context) (sent, claimed int, err error) {
	if s.Store == nil {
		return 0, 0, errors.New("billable outbox store is not configured")
	}
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	start := time.Now()
	items, err := s.Store.ClaimDue(ctx, s.now(), outboxBatchSize, outboxClaimLease)
	if s.Metrics != nil {
		s.Metrics.OutboxClaim.Observe(start, err == nil)
	}
	if err != nil || len(items) == 0 {
		return 0, 0, err
	}

	// Keep the number of callbacks below the DSP's SQL connection limit.
	batchCtx, cancel := context.WithTimeout(ctx, outboxClaimLease/2)
	defer cancel()
	var completed, next atomic.Int32
	var workers sync.WaitGroup
	for range min(outboxParallelism, len(items)) {
		workers.Go(func() {
			// A slow destination must not stall unrelated items on the same worker.
			for batchCtx.Err() == nil {
				i := int(next.Add(1) - 1)
				if i >= len(items) {
					return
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

func (s *Sender) deliver(ctx context.Context, item OutboxItem) bool {
	ctx, finish := telemetry.Background(ctx, "ssp.outbox.deliver")
	defer finish()
	outcome := "unknown"
	httpStatus := 0
	defer func() {
		telemetry.Payload(ctx, "outbox.result", map[string]any{
			"event_id": item.EventID, "auction_id": item.AuctionID,
			"attempt": item.AttemptCount + 1, "http_status": httpStatus, "status": outcome,
		})
	}()
	telemetry.Summary(ctx, attribute.String("messaging.message.id", item.EventID),
		attribute.Int("messaging.delivery.attempt", int(item.AttemptCount)+1))
	start := time.Now()
	status, sendErr := s.send(ctx, item)
	httpStatus = status
	delivered := sendErr == nil && status >= 200 && status < 300
	if s.Metrics != nil {
		s.Metrics.OutboxCallback.Observe(start, delivered)
	}
	switch {
	case delivered:
		outcome = "delivered"
		start = time.Now()
		err := s.Store.MarkDelivered(ctx, item, status)
		if s.Metrics != nil {
			s.Metrics.OutboxAck.Observe(start, err == nil)
		}
		if err != nil {
			outcome = "ack_failed"
			s.log().Warn("failed to mark billable notice delivered", slog.String("event_id", item.EventID), slog.Any("error", err))
		}
		return true
	case status == http.StatusTooManyRequests || status >= 500 || sendErr != nil:
		// AttemptCount is the pre-claim value. This attempt consumes one slot.
		if item.AttemptCount >= s.maxAttempts()-1 {
			outcome = "retry_exhausted"
			if err := s.Store.MarkQuarantined(ctx, item, status, "retry_budget_exhausted"); err != nil {
				s.log().Warn("failed to quarantine billable notice", slog.String("event_id", item.EventID), slog.Any("error", err))
			}
			return false
		}
		outcome = "retry_scheduled"
		if err := s.Store.MarkRetry(ctx, item, status, "transport_error", s.now().Add(backoff(item.AttemptCount))); err != nil {
			outcome = "retry_update_failed"
			s.log().Warn("failed to reschedule billable notice", slog.String("event_id", item.EventID), slog.Any("error", err))
		}
	default:
		outcome = "quarantined"
		if err := s.Store.MarkQuarantined(ctx, item, status, fmt.Sprintf("http_%d", status)); err != nil {
			s.log().Warn("failed to quarantine billable notice", slog.String("event_id", item.EventID), slog.Any("error", err))
		}
	}
	return false
}

// Run drains due work without waiting between batches. The poll interval
// limits idle and failed claim attempts, not delivery throughput.
func (s *Sender) Run(ctx context.Context, interval time.Duration) {
	delay := interval
	for ctx.Err() == nil {
		_, claimed, err := s.drain(ctx)
		if err != nil && ctx.Err() == nil {
			s.log().Warn("billable outbox drain failed", slog.Any("error", err))
		}
		if claimed > 0 {
			// Avoid a full second of backlog after a brief gap in steady traffic.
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

func (s *Sender) send(ctx context.Context, item OutboxItem) (int, error) {
	if s.Client == nil {
		return 0, errors.New("billable outbox client is not configured")
	}
	body, err := json.Marshal(map[string]any{
		"event_id":         item.EventID,
		"source_event_key": item.SourceEventKey,
		"auction_id":       item.AuctionID,
		"bid_id":           item.BidID,
		"imp_id":           item.ImpID,
		"reservation_ref":  item.ReservationRef,
		"amount_micros":    item.AmountMicros,
		"currency":         item.Currency,
		"occurred_at":      item.OccurredAt.UTC().Format(time.RFC3339Nano),
	})
	if err != nil {
		return 0, err
	}
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(callCtx, http.MethodPost, item.BURLTarget, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	request.Header.Set("Content-Type", "application/json")
	if len(s.SigningSecret) > 0 {
		if err := requestauth.SignRequest(request, body, s.SigningSecret, s.now()); err != nil {
			return 0, err
		}
	}
	// A callback host must never bounce the delivery into an unvalidated
	// target, so redirects are refused even if the injected client allows them.
	client := s.Client
	if client.CheckRedirect == nil {
		clone := *client
		clone.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
		client = &clone
	}
	response, err := telemetry.Do(client, request, "ssp.dsp.billable_notice")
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

func (s *Sender) maxAttempts() uint32 {
	if s.MaxAttempts > 0 {
		return s.MaxAttempts
	}
	return 8
}

func (s *Sender) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Sender) log() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

func backoff(attempt uint32) time.Duration {
	seconds := 1 << min(attempt, 8)
	if seconds > 300 {
		seconds = 300
	}
	return time.Duration(seconds) * time.Second
}

func targetHost(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return parsed.Hostname()
}

func (s *Store) selectDue(ctx context.Context, tx *sql.Tx, now time.Time, limit int, scope []any) ([]OutboxItem, [][]byte, error) {
	filter := ""
	args := []any{s.tenant, now.UTC()}
	if scope != nil {
		filter = " AND dsp_id=UNHEX(?) AND EXISTS (SELECT 1 FROM ssp_delivery_event e WHERE e.tenant_id=ssp_billable_outbox.tenant_id AND e.event_id=ssp_billable_outbox.event_id AND e.publisher_id=UNHEX(?) AND e.placement_id=UNHEX(?) AND e.creative_id=UNHEX(?))"
		args = append(args, scope...)
	}
	rows, err := tx.QueryContext(ctx, `SELECT event_id, source_event_key, dsp_id, auction_id, bid_id, imp_id,
		reservation_ref, burl_target_url, amount_micros, currency, occurred_at, attempt_count
		FROM ssp_billable_outbox
		WHERE tenant_id = ? AND published_at IS NULL AND status IN ('pending', 'sending') AND next_attempt_at <= ?
		`+filter+` ORDER BY next_attempt_at LIMIT ? FOR UPDATE SKIP LOCKED`, append(args, limit)...)
	if err != nil {
		return nil, nil, fmt.Errorf("select due outbox rows: %w", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("close due rows", "error", err)
		}
	}()
	items := []OutboxItem{}
	eventIDs := make([][]byte, 0, limit)
	for rows.Next() {
		var item OutboxItem
		var eventID, sourceKey, dspID, reservation []byte
		if err := rows.Scan(&eventID, &sourceKey, &dspID, &item.AuctionID, &item.BidID, &item.ImpID,
			&reservation, &item.BURLTarget, &item.AmountMicros, &item.Currency, &item.OccurredAt,
			&item.AttemptCount); err != nil {
			return nil, nil, fmt.Errorf("scan due outbox row: %w", err)
		}
		item.EventID = hex.EncodeToString(eventID)
		item.SourceEventKey = hex.EncodeToString(sourceKey)
		item.DSPID = hex.EncodeToString(dspID)
		item.ReservationRef = string(reservation)
		items = append(items, item)
		eventIDs = append(eventIDs, append([]byte(nil), eventID...))
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return items, eventIDs, nil
}
