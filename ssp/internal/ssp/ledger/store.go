package ledger

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/songfei1983/open-ads/identity/telemetry"
	"log/slog"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/domain"
)

// ErrEntryNotFound is returned when a ledger or outbox row does not exist.
var ErrEntryNotFound = errors.New("ledger entry not found")

// ErrReversalRejected is returned when a reversal violates the append-only
// ledger rules (wrong type, wrong sign, wrong currency or over-reversal).
var ErrReversalRejected = errors.New("reversal rejected")

// ErrExportRange is returned when an export window is inverted or too wide.
var ErrExportRange = errors.New("export range is invalid")

const mysqlDuplicateEntry = 1062

// Store persists SSP delivery events, publisher payables and the billable
// outbox. All financial writes are append-only.
type Store struct {
	db       *sql.DB
	tenant   []byte
	tenantID string
}

// NewStore creates a tenant-scoped ledger repository.
func NewStore(db *sql.DB, tenantID string) (*Store, error) {
	tenant, ok := encodeID(tenantID)
	if !ok {
		return nil, fmt.Errorf("tenant id %q is not a 32-hex UUID", tenantID)
	}
	return &Store{db: db, tenant: tenant, tenantID: normalizeID(tenantID)}, nil
}

// Impression is the authenticated event context recovered from a sealed token.
type Impression struct {
	AuctionID      string
	BidID          string
	ImpID          string
	PublisherID    string
	PropertyID     string
	PlacementID    string
	DSPID          string
	CreativeID     string
	Currency       string
	AmountMicros   domain.Micros
	OccurredAt     time.Time
	ReservationRef string
	BURLTarget     string
	PolicyVersion  uint64
	EventType      string
}

// ImpressionResult reports whether the impression was newly booked.
type ImpressionResult struct {
	EventID string
	Status  string // "accepted" for a new event, "duplicate" for a replay
}

// RecordImpression writes the delivery event, the publisher payable entry and
// the billable outbox row in one transaction. A replay of the same source event
// returns the original event id and books nothing.
func (s *Store) RecordImpression(ctx context.Context, imp Impression) (result ImpressionResult, resultErr error) {
	return s.recordImpression(ctx, imp, nil, nil)
}

type impressionAppend func(context.Context, *sql.Tx, []byte) error

func (a impressionAppend) write(ctx context.Context, tx *sql.Tx, event []byte) error {
	if a == nil {
		return nil
	}
	return a(ctx, tx, event)
}

func (s *Store) recordImpression(ctx context.Context, imp Impression, tx *sql.Tx, appendFact impressionAppend) (result ImpressionResult, resultErr error) {
	ctx, finish := telemetry.Stage(ctx, "storage", "mariadb.impression")
	defer finish()
	defer func() { traceImpression(ctx, imp, result, resultErr) }()
	eventType := imp.EventType
	if eventType == "" {
		eventType = EventTypeImpression
	}
	occurredAt := imp.OccurredAt.UTC()
	if occurredAt.IsZero() {
		occurredAt = time.Now().UTC()
	}
	publisher, property, placement, err := validateImpression(imp)
	if err != nil {
		return ImpressionResult{}, err
	}
	dsp, _ := encodeID(imp.DSPID)
	creative, _ := encodeID(imp.CreativeID)

	sourceKey := SourceEventKey(s.tenantID, imp.AuctionID, imp.BidID, imp.ImpID, eventType, 1)
	eventID, eventBytes, err := newImpressionID()
	if err != nil {
		return ImpressionResult{}, err
	}

	if tx == nil {
		tx, err = s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	}
	if err != nil {
		return ImpressionResult{}, fmt.Errorf("begin impression transaction: %w", err)
	}
	defer rollback(tx)

	_, err = tx.ExecContext(ctx, `INSERT INTO ssp_delivery_event
		(tenant_id, event_id, source_event_key, event_type, auction_id, bid_id, imp_id,
		 publisher_id, property_id, placement_id, dsp_id, creative_id, currency, amount_micros,
		 occurred_at, received_at, schema_version)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)`,
		s.tenant, eventBytes, sourceKey[:], eventType, imp.AuctionID, imp.BidID, imp.ImpID,
		publisher, property, placement, nullBytes(dsp), nullBytes(creative), imp.Currency,
		int64(imp.AmountMicros), occurredAt, time.Now().UTC())
	if err != nil {
		if appendFact == nil && isDuplicate(err) {
			rollback(tx)
			return s.duplicateImpression(ctx, sourceKey)
		}
		return ImpressionResult{}, fmt.Errorf("insert delivery event: %w", err)
	}

	if err := s.insertPayable(ctx, tx, imp, sourceKey, eventBytes, publisher, dsp, occurredAt); err != nil {
		return ImpressionResult{}, err
	}
	if err := appendFact.write(ctx, tx, eventBytes); err != nil {
		return ImpressionResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return ImpressionResult{}, fmt.Errorf("commit impression transaction: %w", err)
	}
	return ImpressionResult{EventID: eventID, Status: "accepted"}, nil
}

func traceImpression(ctx context.Context, imp Impression, result ImpressionResult, resultErr error) {
	status := result.Status
	if resultErr != nil {
		status = "transaction_failed"
	}
	telemetry.Payload(ctx, "ledger.result", map[string]any{
		"auction_id": imp.AuctionID, "creative_id": imp.CreativeID, "event_id": result.EventID,
		"status": status, "payable_recorded": status == "accepted",
		"outbox_pending": status == "accepted" && imp.BURLTarget != "",
	})
}

func validateImpression(imp Impression) ([]byte, []byte, []byte, error) {
	if imp.AmountMicros <= 0 {
		return nil, nil, nil, fmt.Errorf("impression amount must be positive")
	}
	if imp.Currency == "" || len(imp.Currency) != 3 {
		return nil, nil, nil, fmt.Errorf("impression currency must be a 3-letter code")
	}
	publisher, okPublisher := encodeID(imp.PublisherID)
	property, okProperty := encodeID(imp.PropertyID)
	placement, okPlacement := encodeID(imp.PlacementID)
	if !okPublisher || !okProperty || !okPlacement {
		return nil, nil, nil, fmt.Errorf("impression identifiers are incomplete")
	}
	return publisher, property, placement, nil
}

func (s *Store) insertPayable(ctx context.Context, tx *sql.Tx, imp Impression, sourceKey [32]byte, eventBytes, publisher, dsp []byte, occurredAt time.Time) error {
	idempotency := PayableIdempotencyKey(sourceKey)
	policyVersion := imp.PolicyVersion
	if policyVersion == 0 {
		policyVersion = 1
	}
	entryID, err := domain.NewUUIDv7()
	if err != nil {
		return fmt.Errorf("create payable entry id: %w", err)
	}
	entryBytes, err := hex.DecodeString(entryID)
	if err != nil {
		return fmt.Errorf("decode entry id: %w", err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO publisher_payable_ledger
		(tenant_id, entry_id, idempotency_key, source_event_id, publisher_id, auction_id, imp_id,
		 entry_type, amount_micros, reverses_entry_id, currency, publisher_policy_version,
		 occurred_at, recorded_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'billable', ?, NULL, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE entry_id = entry_id`,
		s.tenant, entryBytes, idempotency[:], eventBytes, publisher, imp.AuctionID, imp.ImpID,
		int64(imp.AmountMicros), imp.Currency, policyVersion, occurredAt, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("insert publisher payable: %w", err)
	}

	if imp.BURLTarget != "" {
		_, err = tx.ExecContext(ctx, `INSERT INTO ssp_billable_outbox
			(tenant_id, event_id, source_event_key, dsp_id, auction_id, bid_id, imp_id, reservation_ref,
			 burl_target_url, amount_micros, currency, occurred_at, attempt_count, next_attempt_at, status)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, 'pending')
			ON DUPLICATE KEY UPDATE event_id = event_id`,
			s.tenant, eventBytes, sourceKey[:], dsp, imp.AuctionID, imp.BidID, imp.ImpID,
			[]byte(imp.ReservationRef), imp.BURLTarget, int64(imp.AmountMicros), imp.Currency,
			occurredAt, time.Now().UTC())
		if err != nil {
			return fmt.Errorf("insert billable outbox: %w", err)
		}
	}

	return nil
}

// PayableEntry is the read projection of one publisher ledger row.
type PayableEntry struct {
	EntryID       string    `json:"entry_id"`
	SourceEventID string    `json:"source_event_id"`
	PublisherID   string    `json:"publisher_id"`
	AuctionID     string    `json:"auction_id"`
	ImpID         string    `json:"imp_id"`
	EntryType     string    `json:"entry_type"`
	AmountMicros  int64     `json:"amount_micros"`
	Reverses      string    `json:"reverses_entry_id,omitempty"`
	Currency      string    `json:"currency"`
	OccurredAt    time.Time `json:"occurred_at"`
	RecordedAt    time.Time `json:"recorded_at"`
}

// ListPayable returns the newest publisher ledger entries.
func (s *Store) ListPayable(ctx context.Context, limit int) ([]PayableEntry, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `SELECT entry_id, source_event_id, publisher_id, auction_id, imp_id,
		entry_type, amount_micros, COALESCE(reverses_entry_id, ''), currency, occurred_at, recorded_at
		FROM publisher_payable_ledger WHERE tenant_id = ? ORDER BY recorded_at DESC LIMIT ?`, s.tenant, limit)
	if err != nil {
		return nil, fmt.Errorf("list publisher payable: %w", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("close query rows", "error", err)
		}
	}()

	entries := []PayableEntry{}
	for rows.Next() {
		var entryID, sourceEvent, publisher, reverses []byte
		var entry PayableEntry
		if err := rows.Scan(&entryID, &sourceEvent, &publisher, &entry.AuctionID, &entry.ImpID,
			&entry.EntryType, &entry.AmountMicros, &reverses, &entry.Currency,
			&entry.OccurredAt, &entry.RecordedAt); err != nil {
			return nil, fmt.Errorf("scan publisher payable: %w", err)
		}
		entry.EntryID = hex.EncodeToString(entryID)
		entry.SourceEventID = hex.EncodeToString(sourceEvent)
		entry.PublisherID = hex.EncodeToString(publisher)
		if len(reverses) > 0 {
			entry.Reverses = hex.EncodeToString(reverses)
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

// Reversal appends a counter-entry against one original billable entry.
type Reversal struct {
	EntryID      string
	AmountMicros domain.Micros // positive magnitude; stored negated
	Reason       string
	Actor        string
	RequestID    string
}

// AppendPayableReversal appends a reversal entry. Partial reversals are allowed
// while the cumulative reversed magnitude stays within the original amount.
func (s *Store) AppendPayableReversal(ctx context.Context, reversal Reversal) (string, error) {
	if reversal.AmountMicros <= 0 {
		return "", fmt.Errorf("%w: reversal amount must be positive", ErrReversalRejected)
	}
	originalBytes, ok := encodeID(reversal.EntryID)
	if !ok {
		return "", fmt.Errorf("%w: entry_id must be a 32-hex UUID", ErrReversalRejected)
	}

	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return "", fmt.Errorf("begin reversal transaction: %w", err)
	}
	defer rollback(tx)

	var entryType, currency string
	var amount int64
	var publisher, auctionID, impID []byte
	var policyVersion uint64
	var occurredAt time.Time
	err = tx.QueryRowContext(ctx, `SELECT entry_type, amount_micros, currency, publisher_id, auction_id, imp_id,
		publisher_policy_version, occurred_at
		FROM publisher_payable_ledger WHERE tenant_id = ? AND entry_id = ? FOR UPDATE`,
		s.tenant, originalBytes).Scan(&entryType, &amount, &currency, &publisher, &auctionID, &impID,
		&policyVersion, &occurredAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrEntryNotFound
	}
	if err != nil {
		return "", fmt.Errorf("lock original payable entry: %w", err)
	}
	if entryType != "billable" {
		return "", fmt.Errorf("%w: only billable entries can be reversed", ErrReversalRejected)
	}

	return s.applyReversal(ctx, tx, reversal, originalBytes, amount, policyVersion, occurredAt)
}

// reversalHistory reads one tenant's history while the original entry is locked.
type reversalHistory interface {
	lookup(context.Context, [32]byte) (id []byte, found bool, err error)
	reversedMicros(context.Context) (int64, error)
}

type lockedReversalHistory struct {
	tx               *sql.Tx
	tenant, original []byte
}

func (h lockedReversalHistory) lookup(ctx context.Context, key [32]byte) ([]byte, bool, error) {
	var existing []byte
	err := h.tx.QueryRowContext(ctx, `SELECT entry_id FROM publisher_payable_ledger
 WHERE tenant_id = ? AND idempotency_key = ?`, h.tenant, key[:]).Scan(&existing)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	return existing, err == nil, err
}

func (h lockedReversalHistory) reversedMicros(ctx context.Context) (int64, error) {
	var reversed int64
	err := h.tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(-amount_micros), 0) FROM publisher_payable_ledger
 WHERE tenant_id = ? AND reverses_entry_id = ?`, h.tenant, h.original).Scan(&reversed)
	return reversed, err
}

// A replay consumes no additional balance, even after the last refund.
func checkReversal(ctx context.Context, h reversalHistory, key [32]byte, amount, requested int64) ([]byte, bool, error) {
	existing, found, err := h.lookup(ctx, key)
	if err != nil {
		return nil, false, fmt.Errorf("check replayed reversal: %w", err)
	}
	if found {
		return existing, true, nil
	}
	reversed, err := h.reversedMicros(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("sum existing reversals: %w", err)
	}
	if reversed < 0 || reversed > amount || requested > amount-reversed {
		return nil, false, fmt.Errorf("%w: cumulative reversal exceeds the original amount", ErrReversalRejected)
	}
	return nil, false, nil
}

func (s *Store) applyReversal(ctx context.Context, tx *sql.Tx, reversal Reversal, originalBytes []byte,
	amount int64, policyVersion uint64, occurredAt time.Time) (string, error) {
	history := lockedReversalHistory{tx, s.tenant, originalBytes}
	idempotency := reversalKey(originalBytes, int64(reversal.AmountMicros), reversal.Reason)
	existing, replay, err := checkReversal(ctx, history, idempotency, amount, int64(reversal.AmountMicros))
	if err != nil {
		return "", err
	}
	if replay {
		if commitErr := tx.Commit(); commitErr != nil {
			return "", fmt.Errorf("commit replayed reversal: %w", commitErr)
		}
		return hex.EncodeToString(existing), nil
	}

	entryID, err := domain.NewUUIDv7()
	if err != nil {
		return "", fmt.Errorf("create reversal entry id: %w", err)
	}
	entryBytes, err := hex.DecodeString(entryID)
	if err != nil {
		return "", fmt.Errorf("decode entry id: %w", err)
	}
	now := time.Now().UTC()
	_, err = tx.ExecContext(ctx, `INSERT INTO publisher_payable_ledger
		(tenant_id, entry_id, idempotency_key, source_event_id, publisher_id, auction_id, imp_id,
		 entry_type, amount_micros, reverses_entry_id, currency, publisher_policy_version,
		 occurred_at, recorded_at)
		SELECT ?, ?, ?, source_event_id, publisher_id, auction_id, imp_id,
		 'reversal', ?, ?, currency, ?, ?, ?
		FROM publisher_payable_ledger WHERE tenant_id = ? AND entry_id = ?`,
		s.tenant, entryBytes, idempotency[:], -int64(reversal.AmountMicros), originalBytes,
		policyVersion, occurredAt, now, s.tenant, originalBytes)
	if err != nil {
		return "", fmt.Errorf("insert payable reversal: %w", err)
	}
	if err := appendReversalAudit(ctx, tx, s.tenant, entryBytes, originalBytes,
		int64(reversal.AmountMicros), reversal, now); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("commit payable reversal: %w", err)
	}
	return entryID, nil
}

// PublisherTotal aggregates one publisher over an export window.
type PublisherTotal struct {
	PublisherID      string `json:"publisher_id"`
	Currency         string `json:"currency"`
	BillableMicros   int64  `json:"billable_micros"`
	ReversalMicros   int64  `json:"reversal_micros"`
	NetPayableMicros int64  `json:"net_payable_micros"`
	EntryCount       int    `json:"entry_count"`
}

// ExportSummary is the read-only reconciliation view of the payable ledger.
// It is not a payment instruction.
type ExportSummary struct {
	From        string           `json:"from,omitempty"`
	To          string           `json:"to,omitempty"`
	GeneratedAt time.Time        `json:"generated_at"`
	Totals      []PublisherTotal `json:"totals"`
}

// ExportPayable aggregates the ledger by publisher for an occurred_at window.
// Net payable is billable minus reversals; nothing here is paid out.
func (s *Store) ExportPayable(ctx context.Context, from, to time.Time) (ExportSummary, error) {
	if !from.IsZero() && !to.IsZero() && to.Before(from) {
		return ExportSummary{}, fmt.Errorf("%w: to must not precede from", ErrExportRange)
	}
	if !from.IsZero() && !to.IsZero() && to.Sub(from) > 400*24*time.Hour {
		return ExportSummary{}, fmt.Errorf("%w: window must not exceed 400 days", ErrExportRange)
	}
	query := `SELECT publisher_id, currency,
		COALESCE(SUM(CASE WHEN entry_type = 'billable' THEN amount_micros ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN entry_type = 'reversal' THEN -amount_micros ELSE 0 END), 0),
		COUNT(*)
		FROM publisher_payable_ledger WHERE tenant_id = ?`
	args := []any{s.tenant}
	if !from.IsZero() {
		query += " AND occurred_at >= ?"
		args = append(args, from.UTC())
	}
	if !to.IsZero() {
		query += " AND occurred_at < ?"
		args = append(args, to.UTC())
	}
	query += " GROUP BY publisher_id, currency ORDER BY publisher_id"

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return ExportSummary{}, fmt.Errorf("export payable ledger: %w", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("close query rows", "error", err)
		}
	}()

	summary := ExportSummary{GeneratedAt: time.Now().UTC(), Totals: []PublisherTotal{}}
	if !from.IsZero() {
		summary.From = from.UTC().Format(time.RFC3339)
	}
	if !to.IsZero() {
		summary.To = to.UTC().Format(time.RFC3339)
	}
	for rows.Next() {
		var publisher []byte
		var total PublisherTotal
		if err := rows.Scan(&publisher, &total.Currency, &total.BillableMicros,
			&total.ReversalMicros, &total.EntryCount); err != nil {
			return ExportSummary{}, fmt.Errorf("scan payable export: %w", err)
		}
		total.PublisherID = hex.EncodeToString(publisher)
		total.NetPayableMicros = total.BillableMicros - total.ReversalMicros
		summary.Totals = append(summary.Totals, total)
	}
	return summary, rows.Err()
}

func appendReversalAudit(ctx context.Context, tx *sql.Tx, tenant, entryBytes, originalBytes []byte,
	amount int64, reversal Reversal, now time.Time) error {
	auditID, err := domain.NewUUIDv7()
	if err != nil {
		return fmt.Errorf("create audit id: %w", err)
	}
	auditBytes, err := hex.DecodeString(auditID)
	if err != nil {
		return fmt.Errorf("decode audit id: %w", err)
	}
	actor := strings.TrimSpace(reversal.Actor)
	if actor == "" {
		actor = "finance-operator"
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO publisher_payable_audit
		(tenant_id, audit_id, entry_id, reverses_entry_id, action, amount_micros, reason, actor, request_id, recorded_at)
		VALUES (?, ?, ?, ?, 'reversal', ?, ?, ?, ?, ?)`,
		tenant, auditBytes, entryBytes, originalBytes, -amount, reversal.Reason, actor,
		nullString(reversal.RequestID), now)
	if err != nil {
		return fmt.Errorf("insert payable reversal audit: %w", err)
	}
	return nil
}

// AuditEntry is one immutable ledger adjustment record.
type AuditEntry struct {
	AuditID      string    `json:"audit_id"`
	EntryID      string    `json:"entry_id"`
	Reverses     string    `json:"reverses_entry_id,omitempty"`
	Action       string    `json:"action"`
	AmountMicros int64     `json:"amount_micros"`
	Reason       string    `json:"reason"`
	Actor        string    `json:"actor"`
	RequestID    string    `json:"request_id,omitempty"`
	RecordedAt   time.Time `json:"recorded_at"`
}

// ListPayableAudit returns the newest adjustment audit rows.
func (s *Store) ListPayableAudit(ctx context.Context, limit int) ([]AuditEntry, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `SELECT audit_id, entry_id, reverses_entry_id, action,
		amount_micros, reason, actor, request_id, recorded_at
		FROM publisher_payable_audit WHERE tenant_id = ? ORDER BY recorded_at DESC LIMIT ?`, s.tenant, limit)
	if err != nil {
		return nil, fmt.Errorf("list payable audit: %w", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			slog.Warn("close query rows", "error", err)
		}
	}()

	entries := []AuditEntry{}
	for rows.Next() {
		var auditID, entryID []byte
		var reverses []byte
		var requestID sql.NullString
		var entry AuditEntry
		if err := rows.Scan(&auditID, &entryID, &reverses, &entry.Action, &entry.AmountMicros,
			&entry.Reason, &entry.Actor, &requestID, &entry.RecordedAt); err != nil {
			return nil, fmt.Errorf("scan payable audit: %w", err)
		}
		entry.AuditID = hex.EncodeToString(auditID)
		entry.EntryID = hex.EncodeToString(entryID)
		if len(reverses) > 0 {
			entry.Reverses = hex.EncodeToString(reverses)
		}
		entry.RequestID = requestID.String
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

func nullString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func isDuplicate(err error) bool {
	var mysqlErr *mysql.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == mysqlDuplicateEntry
}

func nullBytes(value []byte) any {
	if len(value) == 0 {
		return nil
	}
	return value
}

// reversalKey makes a reversal idempotent by content: repeating the same
// original/amount/reason triple returns the first entry instead of appending.
func reversalKey(original []byte, amount int64, reason string) [32]byte {
	digest := sha256.New()
	digest.Write([]byte("openads.payable.reversal.v1"))
	digest.Write(original)
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(amount))
	digest.Write(buf[:])
	digest.Write([]byte(reason))
	var key [32]byte
	copy(key[:], digest.Sum(nil))
	return key
}

func rollback(tx *sql.Tx) {
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		slog.Error("roll back transaction", "error", err)
	}
}

func (s *Store) duplicateImpression(ctx context.Context, sourceKey [32]byte) (ImpressionResult, error) {
	var existing []byte
	if queryErr := s.db.QueryRowContext(ctx, `SELECT event_id FROM ssp_delivery_event
				WHERE tenant_id = ? AND source_event_key = ?`, s.tenant, sourceKey[:]).Scan(&existing); queryErr != nil {
		return ImpressionResult{}, fmt.Errorf("read duplicate delivery event: %w", queryErr)
	}
	return ImpressionResult{EventID: hex.EncodeToString(existing), Status: "duplicate"}, nil
}

func newImpressionID() (string, []byte, error) {
	eventID, err := domain.NewUUIDv7()
	if err != nil {
		return "", nil, fmt.Errorf("create delivery event id: %w", err)
	}
	eventBytes, err := hex.DecodeString(eventID)
	if err != nil {
		return "", nil, fmt.Errorf("decode event id: %w", err)
	}
	return eventID, eventBytes, nil
}
