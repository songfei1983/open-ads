package lease

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/observability"
	"github.com/songfei1983/open-ads/identity/telemetry"
)

// Reserver handles budget checks and holds for bids and settlement for notices.
type Reserver interface {
	ReserveForBid(ctx context.Context, id string, demands []Demand, now time.Time) (Reservation, error)
	Settle(id string, outcome Outcome, actual domain.Micros, now time.Time) (Reservation, error)
	AvailableForBid(ctx context.Context, scopeID string, now time.Time) (domain.Micros, error)
}

// SettlementParams encapsulates the data needed to finalize a reservation in MariaDB.
type SettlementParams struct {
	TenantID       string
	ReservationID  string
	Outcome        Outcome // "loss" or "billable"
	ActualAmount   domain.Micros
	Currency       string
	SourceEventKey string
	Demands        []Demand
	LeaseIDs       map[string]string

	// Metadata for billable delivery events and advertiser spend ledger:
	EventID      string
	AuctionID    string
	BidID        string
	ImpID        string
	AdvertiserID string
	CampaignID   string
	LineItemID   string
	CreativeID   string
	OccurredAt   time.Time
}

// AccountRecord represents a row from the budget_account table.
type AccountRecord struct {
	TenantID          string
	LineItemID        string
	BudgetScope       string
	PeriodStart       time.Time
	Currency          string
	BudgetLimitMicros domain.Micros
	SpentMicros       domain.Micros
	LeasedMicros      domain.Micros
	Version           uint64
	UpdatedAt         time.Time
}

// LeaseRecord represents a row from the budget_lease table.
type LeaseRecord struct {
	TenantID             string
	LeaseID              string
	LineItemID           string
	BudgetScope          string
	PeriodStart          time.Time
	OwnerInstance        string
	AmountMicros         domain.Micros
	HeldMicros           domain.Micros
	SettlementGraceUntil time.Time
	Status               string
	ExpiresAt            time.Time
}

// SQLBudgetStore manages persistent budget accounts, leases, and settlements in MariaDB.
type SQLBudgetStore struct {
	pairUnavailable   atomic.Bool
	SettlementMetrics *observability.SettlementMetrics // Optional, set before serving.
	db                *sql.DB
	tenantID          []byte
	settlementCache   settlementCache
	settlements       settlementLimiter
}

// NewSQLBudgetStore creates a new MariaDB budget repository scoped to a tenant.
func NewSQLBudgetStore(db *sql.DB, tenantID string) (*SQLBudgetStore, error) {
	if db == nil {
		return nil, errors.New("database is required")
	}
	tenantBytes, err := normalizeUUIDBytes(tenantID)
	if err != nil {
		return nil, fmt.Errorf("tenant id: %w", err)
	}
	return &SQLBudgetStore{db: db, tenantID: tenantBytes}, nil
}

// EnsureAccount creates or updates a budget account for a line item and scope.
// UTC period_start is truncated to day (YYYY-MM-DD) for daily scopes.
func (s *SQLBudgetStore) EnsureAccount(ctx context.Context, lineItemID, scope string, periodStart time.Time, currency string, limit domain.Micros) error {
	lineItemBytes, err := normalizeUUIDBytes(lineItemID)
	if err != nil {
		return fmt.Errorf("invalid line item ID: %w", err)
	}
	if limit < 0 {
		return domain.ErrNegativeAmount
	}
	scope = strings.ToLower(strings.TrimSpace(scope))
	if scope == "" {
		scope = "daily"
	}
	normPeriod := normalizePeriodStart(scope, periodStart)
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if len(currency) != 3 {
		currency = "USD"
	}

	_, err = s.db.ExecContext(ctx, `INSERT INTO budget_account
		(tenant_id, line_item_id, budget_scope, period_start, currency, budget_limit_micros, spent_micros, leased_micros, version, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, 0, 0, 1, NOW(6))
		ON DUPLICATE KEY UPDATE budget_limit_micros = VALUES(budget_limit_micros), updated_at = NOW(6)`,
		s.tenantID, lineItemBytes, scope, normPeriod, currency, limit)
	if err != nil {
		return fmt.Errorf("ensure budget account: %w", err)
	}
	return nil
}

// AllocateLease atomically reserves an available budget slice from budget_account into a new budget_lease.
func (s *SQLBudgetStore) AllocateLease(ctx context.Context, lineItemID, scope string, periodStart time.Time, ownerInstance string, requested domain.Micros, duration time.Duration) (LeaseGrant, error) {
	ctx, finish := telemetry.Stage(ctx, "storage", "mariadb.budget.allocate")
	defer finish()
	if requested <= 0 {
		return LeaseGrant{}, ErrInvalidLease
	}
	lineItemBytes, err := normalizeUUIDBytes(lineItemID)
	if err != nil {
		return LeaseGrant{}, fmt.Errorf("invalid line item ID: %w", err)
	}
	scope = strings.ToLower(strings.TrimSpace(scope))
	normPeriod := normalizePeriodStart(scope, periodStart)

	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return LeaseGrant{}, fmt.Errorf("begin allocate lease tx: %w", err)
	}
	defer rollbackTx(tx)

	granted, err := s.holdBudget(ctx, tx, lineItemBytes, scope, normPeriod, requested)
	if err != nil {
		return LeaseGrant{}, err
	}

	leaseUUID, err := domain.NewUUIDv7()
	if err != nil {
		return LeaseGrant{}, fmt.Errorf("generate lease ID: %w", err)
	}
	leaseBytes, err := hex.DecodeString(leaseUUID)
	if err != nil {
		return LeaseGrant{}, fmt.Errorf("decode lease ID: %w", err)
	}
	now := time.Now().UTC()
	expiresAt := now.Add(duration)
	graceUntil := expiresAt.Add(300 * time.Second) // 300s settlement grace window

	_, err = tx.ExecContext(ctx, `INSERT INTO budget_lease
		(tenant_id, lease_id, line_item_id, budget_scope, period_start, owner_instance, amount_micros, held_micros, settlement_grace_until, status, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, 'active', ?)`,
		s.tenantID, leaseBytes, lineItemBytes, scope, normPeriod, ownerInstance, granted, graceUntil, expiresAt)
	if err != nil {
		return LeaseGrant{}, fmt.Errorf("insert budget lease: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return LeaseGrant{}, fmt.Errorf("commit allocate lease tx: %w", err)
	}

	scopeID := scope
	if lineItemID != "" {
		scopeID = lineItemID + ":" + scope
	}
	return LeaseGrant{
		ScopeID:   scopeID,
		LeaseID:   leaseUUID,
		Available: domain.Micros(granted),
		Held:      0,
		ExpiresAt: expiresAt,
	}, nil
}

func (s *SQLBudgetStore) holdBudget(ctx context.Context, tx *sql.Tx, lineItemBytes []byte, scope string, normPeriod time.Time, requested domain.Micros) (int64, error) {
	var limit, spent, leased int64
	var version uint64
	err := tx.QueryRowContext(ctx, `SELECT budget_limit_micros, spent_micros, leased_micros, version
		FROM budget_account WHERE tenant_id = ? AND line_item_id = ? AND budget_scope = ? AND period_start = ? FOR UPDATE`,
		s.tenantID, lineItemBytes, scope, normPeriod).Scan(&limit, &spent, &leased, &version)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrInsufficientBudget
		}
		return 0, fmt.Errorf("query budget account: %w", err)
	}

	available := limit - (spent + leased)
	if available <= 0 {
		return 0, ErrInsufficientBudget
	}
	granted := int64(requested)
	if granted > available {
		granted = available
	}

	_, err = tx.ExecContext(ctx, `UPDATE budget_account
		SET leased_micros = leased_micros + ?, version = version + 1, updated_at = NOW(6)
		WHERE tenant_id = ? AND line_item_id = ? AND budget_scope = ? AND period_start = ?`,
		granted, s.tenantID, lineItemBytes, scope, normPeriod)
	if err != nil {
		return 0, fmt.Errorf("update leased micros on budget account: %w", err)
	}
	return granted, nil
}

// SettleReservation finalizes a reservation in MariaDB, updating lease held amounts,
// account spent/leased balances, recording settlements, delivery events, and ledgers.
func (s *SQLBudgetStore) SettleReservation(ctx context.Context, params SettlementParams) error {
	ctx, finish := telemetry.Stage(ctx, "storage", "mariadb.settlement")
	defer finish()
	if params.ReservationID == "" || len(params.Demands) == 0 || params.ActualAmount < 0 || (params.Outcome != OutcomeLoss && params.Outcome != OutcomeBillable) {
		return ErrInvalidSettlement
	}
	if params.Outcome == OutcomeLoss && params.ActualAmount != 0 {
		return ErrInvalidSettlement
	}
	for _, demand := range params.Demands {
		if demand.AmountMicros <= 0 || params.ActualAmount > demand.AmountMicros {
			return fmt.Errorf("%w: invalid reserved or actual amount", ErrInvalidSettlement)
		}
	}
	resBytes, err := normalizeUUIDBytes(params.ReservationID)
	if err != nil {
		return fmt.Errorf("invalid reservation ID: %w", err)
	}
	if s.settlementCache.client == nil {
		return s.settleReservation(ctx, params, resBytes)
	}
	return s.settlementCache.settle(ctx, params, resBytes, s.settleReservation)
}

// checkSettlementReplay finishes the transaction on a matching or conflicting receipt.
func (s *SQLBudgetStore) checkSettlementReplay(ctx context.Context, tx *sql.Tx, params SettlementParams, resBytes, sourceKeyBytes []byte) (bool, error) {
	var existingOutcome string
	var existingActual int64
	err := tx.QueryRowContext(ctx, `SELECT outcome, actual_amount_micros
		FROM budget_reservation_settlement WHERE tenant_id = ? AND reservation_id = ? LIMIT 1 FOR UPDATE`,
		s.tenantID, resBytes).Scan(&existingOutcome, &existingActual)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return true, fmt.Errorf("check existing reservation settlement: %w", err)
	}
	if existingOutcome == string(params.Outcome) && existingActual == int64(params.ActualAmount) {
		// Idempotent success
		return true, tx.Commit()
	}
	// Conflicting terminal outcome or amount
	qID, err := domain.NewUUIDv7()
	if err != nil {
		return true, fmt.Errorf("create conflict quarantine id: %w", err)
	}
	qBytes, err := hex.DecodeString(qID)
	if err != nil {
		return true, fmt.Errorf("decode conflict quarantine id: %w", err)
	}
	payloadHash := sha256.Sum256([]byte(fmt.Sprintf("%s:%d", params.Outcome, params.ActualAmount)))
	_, err = tx.ExecContext(ctx, `INSERT INTO dsp_notice_quarantine
			(tenant_id, quarantine_id, reservation_id, source_event_key, outcome, reason_code, payload_hash, status, received_at)
			VALUES (?, ?, ?, ?, ?, 'settlement_conflict', ?, 'pending', NOW(6))
			ON DUPLICATE KEY UPDATE reason_code = VALUES(reason_code)`,
		s.tenantID, qBytes, resBytes, sourceKeyBytes, string(params.Outcome), payloadHash[:])
	if err != nil {
		return true, fmt.Errorf("persist conflict quarantine: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return true, fmt.Errorf("commit conflict quarantine: %w", err)
	}
	return true, fmt.Errorf("%w: conflicting outcome %q for reservation %q", ErrReservationConflict, params.Outcome, params.ReservationID)
}

func (s *SQLBudgetStore) settleReservation(ctx context.Context, params SettlementParams, resBytes []byte) error {
	trace := s.SettlementMetrics.Start(params.Outcome == OutcomeBillable)
	// Queue before BeginTx so hot leases cannot occupy the entire pool
	// waiting on the first FOR UPDATE. SQL remains authoritative across replicas.
	if len(params.Demands) > 0 {
		if id := params.LeaseIDs[params.Demands[0].ScopeID]; id != "" {
			release, err := s.settlements.acquire(ctx, id)
			trace.Mark(observability.Queue)
			if err != nil {
				return err
			}
			defer release()
		}
	}
	if !s.pairUnavailable.Load() {
		if pair := pairFor(params); pair != nil {
			err := s.settleTx(ctx, params, resBytes, pair, &trace)
			if !errors.Is(err, errIndividualChecks) {
				return err
			}
		}
	}
	return s.settleTx(ctx, params, resBytes, nil, &trace)
}

func (s *SQLBudgetStore) settleTx(ctx context.Context, params SettlementParams, resBytes []byte, pair *runtimePair, trace *observability.SettlementTrace) error {
	sourceKeyBytes := normalize32Bytes(params.SourceEventKey)
	conn, err := s.db.Conn(ctx)
	trace.Mark(observability.Connection)
	if err != nil {
		return fmt.Errorf("acquire settlement connection: %w", err)
	}
	defer closeConnection(conn)
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	trace.Mark(observability.Begin)
	if err != nil {
		return fmt.Errorf("begin settlement tx: %w", err)
	}
	defer rollbackTx(tx)

	// Keep the normal receipt read outside the hot lease lock.
	done, err := s.checkSettlementReplay(ctx, tx, params, resBytes, sourceKeyBytes)
	trace.Mark(observability.Replay)
	if done || err != nil {
		return err
	}

	now := time.Now().UTC()

	currency := strings.ToUpper(strings.TrimSpace(params.Currency))
	if len(currency) != 3 {
		currency = "USD"
	}

	st := settlementTx{store: s, conn: conn, tx: tx, params: params, reservationID: resBytes, source: sourceKeyBytes, currency: currency, now: now, trace: trace}
	var settledLineItem []byte
	if pair != nil {
		if err := st.settlePair(ctx, pair); err != nil {
			return err
		}
		settledLineItem = pair.item
	} else {
		settledLineItem, done, err = st.settleDemands(ctx)
		if done || err != nil {
			return err
		}
	}
	if params.Outcome == OutcomeBillable {
		if err := st.recordBillable(ctx, settledLineItem); err != nil {
			return err
		}
	}

	err = tx.Commit()
	trace.Mark(observability.Commit)
	return err
}

// settlementTx carries a single transaction's inputs across all budget scopes.
// A replay or late notice can terminate the transaction before the normal commit.
type settlementTx struct {
	store                 *SQLBudgetStore
	conn                  *sql.Conn
	tx                    *sql.Tx
	params                SettlementParams
	reservationID, source []byte
	currency              string
	now                   time.Time
	trace                 *observability.SettlementTrace
}

type settlementLease struct {
	id, item           []byte
	scope              string
	period, graceUntil time.Time
	runtime            bool
	held               int64
	status             string
}

func (st *settlementTx) settlePair(ctx context.Context, pair *runtimePair) error {
	err := st.store.applyPair(ctx, st.tx, st.params, pair, st.reservationID, st.source, st.currency, st.now)
	st.trace.Mark(observability.RuntimePair)
	if errors.Is(err, errIndividualChecks) {
		if rb := st.tx.Rollback(); rb != nil {
			return fmt.Errorf("rollback runtime pair: %w", rb)
		}
	}
	return err
}

func (st *settlementTx) settleDemands(ctx context.Context) ([]byte, bool, error) {
	var lineItem []byte
	for i, demand := range st.params.Demands {
		lease, done, err := st.lockLease(ctx, demand, i == 0)
		if done || err != nil {
			return nil, done, err
		}
		if lineItem == nil {
			lineItem = lease.item
		}
		if err := st.updateAccount(ctx, lease, demand); err != nil {
			return nil, false, err
		}
		if done, err := st.recordReceipt(ctx, lease, demand); done || err != nil {
			return nil, done, err
		}
	}
	return lineItem, false, nil
}

func (st *settlementTx) lockLease(ctx context.Context, demand Demand, first bool) (settlementLease, bool, error) {
	var l settlementLease
	leaseID := st.params.LeaseIDs[demand.ScopeID]
	if leaseID == "" {
		// Every applicable scope must settle together to avoid leaking a hold.
		return l, false, fmt.Errorf("%w: missing lease for scope %q", ErrInvalidSettlement, demand.ScopeID)
	}
	id, err := normalizeUUIDBytes(leaseID)
	if err != nil {
		return l, false, fmt.Errorf("invalid lease ID: %w", err)
	}
	l.id = id
	err = st.tx.QueryRowContext(ctx, `SELECT line_item_id, budget_scope, period_start,
   settlement_grace_until, runtime_managed, held_micros, status
   FROM budget_lease WHERE tenant_id = ? AND lease_id = ? FOR UPDATE`,
		st.store.tenantID, id).Scan(&l.item, &l.scope, &l.period, &l.graceUntil, &l.runtime, &l.held, &l.status)
	st.trace.Mark(observability.LeaseLock)
	if errors.Is(err, sql.ErrNoRows) {
		if domain.ValidateUUID32(leaseID) == nil {
			return l, false, fmt.Errorf("%w: persistent lease missing", ErrInvalidSettlement)
		}
		// Materialize a Valkey-only hold for the receipt foreign key and audit trail.
		l.item, l.scope, l.period, l.id, err = st.store.materializeLease(ctx, st.tx, st.params, demand, st.now)
		return l, false, err
	}
	if err != nil {
		return l, false, fmt.Errorf("query lease: %w", err)
	}
	// A concurrent replica may have spent the last hold just before expiry.
	if first && (l.expiredAt(time.Now().UTC()) || l.insufficient(demand)) {
		if done, replayErr := st.store.checkSettlementReplay(ctx, st.tx, st.params, st.reservationID, st.source); done || replayErr != nil {
			return l, done, replayErr
		}
	}
	return l, false, st.releaseHold(ctx, l, demand)
}

func (l settlementLease) expiredAt(now time.Time) bool {
	return !now.Before(l.graceUntil) || (l.runtime && l.status == "expired")
}

func (l settlementLease) insufficient(demand Demand) bool {
	return l.runtime && l.held < int64(demand.AmountMicros)
}

func (st *settlementTx) releaseHold(ctx context.Context, l settlementLease, demand Demand) error {
	// The stored procedure can fall back after rejecting an unmatched lease.
	if l.runtime && demand.ScopeID != hex.EncodeToString(l.item)+":"+l.scope {
		return fmt.Errorf("%w: runtime lease scope mismatch", ErrInvalidSettlement)
	}
	if l.expiredAt(time.Now().UTC()) {
		if err := st.tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			return fmt.Errorf("rollback expired settlement: %w", err)
		}
		closeConnection(st.conn) // Release before opening a separate quarantine transaction.
		if err := st.store.quarantineLateNotice(ctx, st.params, "grace_expired"); err != nil {
			return err
		}
		return fmt.Errorf("%w: scope %q grace ended at %s", ErrSettlementExpired, demand.ScopeID, l.graceUntil.UTC().Format(time.RFC3339))
	}
	if l.insufficient(demand) {
		return fmt.Errorf("%w: runtime lease remaining amount is insufficient", ErrInvalidSettlement)
	}
	// Persisted leases may contain holds for multiple reservations.
	_, err := st.tx.ExecContext(ctx, `UPDATE budget_lease
 SET held_micros = GREATEST(0, held_micros - ?),
     status = IF(runtime_managed AND held_micros > 0, 'active', 'settled')
 WHERE tenant_id = ? AND lease_id = ?`, demand.AmountMicros, st.store.tenantID, l.id)
	st.trace.Mark(observability.LeaseWrite)
	if err != nil {
		return fmt.Errorf("update lease held micros: %w", err)
	}
	return nil
}

func (st *settlementTx) updateAccount(ctx context.Context, l settlementLease, demand Demand) error {
	s, tx, params := st.store, st.tx, st.params
	lineItemBytes, scope, periodStart := l.item, l.scope, l.period
	// Keep the common path to one locking statement per account.
	// Version always changes, even for a zero spend or a released hold.
	var spend domain.Micros
	if params.Outcome == OutcomeBillable {
		spend = params.ActualAmount
	}
	const updateAccount = `UPDATE budget_account
            SET leased_micros = GREATEST(0, leased_micros - ?),
                spent_micros = spent_micros + ?, version = version + 1, updated_at = NOW(6)
            WHERE tenant_id = ? AND line_item_id = ? AND budget_scope = ? AND period_start = ?`
	args := []any{demand.AmountMicros, spend, s.tenantID, lineItemBytes, scope, periodStart}
	result, err := tx.ExecContext(ctx, updateAccount+" AND leased_micros >= ?", append(args, demand.AmountMicros)...)
	st.trace.Mark(observability.AccountWrite)
	if err != nil {
		return fmt.Errorf("update budget account balance: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read budget account update count: %w", err)
	}
	if affected != 0 {
		return nil
	}
	// READ COMMITTED may release a nonmatching row. Lock and recheck
	// before recording drift, then charge exactly once under that lock.
	var accountLeased int64
	if err := tx.QueryRowContext(ctx, `SELECT leased_micros FROM budget_account
			WHERE tenant_id = ? AND line_item_id = ? AND budget_scope = ? AND period_start = ? FOR UPDATE`,
		s.tenantID, lineItemBytes, scope, periodStart).Scan(&accountLeased); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: budget account missing for scope %q", ErrInvalidSettlement, demand.ScopeID)
		}
		return fmt.Errorf("query budget account: %w", err)
	}
	if accountLeased < int64(demand.AmountMicros) {
		if err := s.recordUnderflowQuarantine(ctx, tx, params, demand.ScopeID, accountLeased); err != nil {
			return err
		}
	}

	if _, err := tx.ExecContext(ctx, updateAccount, args...); err != nil {
		return fmt.Errorf("update rechecked budget account: %w", err)
	}
	return nil
}

func (st *settlementTx) recordReceipt(ctx context.Context, l settlementLease, demand Demand) (bool, error) {
	params := st.params
	_, err := st.tx.ExecContext(ctx, `INSERT INTO budget_reservation_settlement
 (tenant_id, reservation_id, budget_scope, period_start, lease_id, source_event_key, outcome, reserved_max_micros, actual_amount_micros, currency, settled_at)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		st.store.tenantID, st.reservationID, l.scope, l.period, l.id, st.source, string(params.Outcome),
		demand.AmountMicros, params.ActualAmount, st.currency, st.now)
	st.trace.Mark(observability.Receipt)
	if err == nil {
		return false, nil
	}
	// At READ COMMITTED both replicas can miss the first lookup.
	// Roll back every scope before consulting the winning receipt.
	// A source-key collision alone must never count as success.
	if isDuplicateKey(err) {
		if done, verifyErr := st.verifyDuplicate(ctx); done || verifyErr != nil {
			return done, verifyErr
		}
		if params.Outcome == OutcomeBillable {
			return false, fmt.Errorf("%w: billable source already settled", ErrReservationConflict)
		}
	}
	return false, fmt.Errorf("insert budget reservation settlement: %w", err)
}

func isDuplicateKey(err error) bool {
	var duplicate *mysql.MySQLError
	return errors.As(err, &duplicate) && duplicate.Number == 1062
}

func (st *settlementTx) verifyDuplicate(ctx context.Context) (bool, error) {
	if rollbackErr := st.tx.Rollback(); rollbackErr != nil {
		return false, fmt.Errorf("rollback duplicate settlement: %w", rollbackErr)
	}
	closeConnection(st.conn) // Verification must not wait for our own connection.
	verify, beginErr := st.store.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if beginErr != nil {
		return false, fmt.Errorf("begin settlement verification: %w", beginErr)
	}
	defer rollbackTx(verify)
	return st.store.checkSettlementReplay(ctx, verify, st.params, st.reservationID, st.source)
}

func billableEventID(eventUUID string) (string, []byte, error) {
	if eventUUID == "" {
		var err error
		eventUUID, err = domain.NewUUIDv7()
		if err != nil {
			return "", nil, fmt.Errorf("create billable event id: %w", err)
		}
	}
	eventBytes, err := normalizeUUIDBytes(eventUUID)
	if err != nil {
		return "", nil, fmt.Errorf("invalid event ID: %w", err)
	}
	return eventUUID, eventBytes, nil
}

// Record the delivery and its spend ledger entry in the same settlement transaction.
// For HTTP notices, resolve attribution from the persisted line item and campaign,
// never from the notice body, so a spoofed notice cannot bill another advertiser.
func (st *settlementTx) recordBillable(ctx context.Context, settledLineItem []byte) error {
	s, tx, params, trace := st.store, st.tx, st.params, st.trace
	currency, now, sourceKeyBytes := st.currency, st.now, st.source
	eventUUID, eventBytes, err := billableEventID(params.EventID)
	if err != nil {
		return err
	}
	advBytes, campBytes, liBytes, err := s.resolveAttribution(ctx, tx, params, settledLineItem)
	trace.Mark(observability.Attribution)
	if err != nil {
		return err
	}
	crBytes := normalizeOptionalUUIDBytes(params.CreativeID)
	occurredAt := params.OccurredAt
	if occurredAt.IsZero() {
		occurredAt = now
	}

	// Exact replays finish at the receipt check. Another reservation must
	// never overwrite a delivery or charge the same event a second time.
	_, err = tx.ExecContext(ctx, `INSERT INTO dsp_delivery_event
			(tenant_id, event_id, source_event_key, event_type, auction_id, bid_id, imp_id,
			 advertiser_id, campaign_id, line_item_id, creative_id, currency, amount_micros, occurred_at, received_at, schema_version)
			VALUES (?, ?, ?, 'billable', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)`,
		s.tenantID, eventBytes, sourceKeyBytes, params.AuctionID, params.BidID, params.ImpID,
		advBytes, campBytes, liBytes, crBytes, currency, params.ActualAmount, occurredAt, now)
	trace.Mark(observability.Delivery)
	if err != nil {
		if isDuplicateKey(err) {
			return fmt.Errorf("%w: billable event already recorded", ErrReservationConflict)
		}
		return fmt.Errorf("insert dsp delivery event: %w", err)
	}

	entryUUID, err := domain.NewUUIDv7()
	if err != nil {
		return fmt.Errorf("create spend ledger id: %w", err)
	}
	entryBytes, err := hex.DecodeString(entryUUID)
	if err != nil {
		return fmt.Errorf("decode spend ledger id: %w", err)
	}
	idempKey := sha256.Sum256([]byte(eventUUID + ":" + params.SourceEventKey))
	// The ledger is append-only: a replay with the same idempotency key is a
	// no-op, never an amount update.
	_, err = tx.ExecContext(ctx, `INSERT INTO advertiser_spend_ledger
			(tenant_id, entry_id, idempotency_key, source_event_id, advertiser_id, campaign_id,
			 line_item_id, entry_type, amount_micros, currency, occurred_at, recorded_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, 'billable', ?, ?, ?, ?)
			ON DUPLICATE KEY UPDATE entry_id = entry_id`,
		s.tenantID, entryBytes, idempKey[:], eventBytes, advBytes, campBytes, liBytes,
		params.ActualAmount, currency, occurredAt, now)
	trace.Mark(observability.Ledger)
	if err != nil {
		return fmt.Errorf("insert advertiser spend ledger: %w", err)
	}
	return nil
}

// resolveAttribution returns the advertiser, campaign and line item that own the
// settled reservation. Explicit caller values win; otherwise the persisted
// line_item/campaign rows are authoritative.
func (s *SQLBudgetStore) resolveAttribution(ctx context.Context, tx *sql.Tx, params SettlementParams, lineItemBytes []byte) (adv, camp, li []byte, err error) {
	if params.LineItemID != "" && params.CampaignID != "" && params.AdvertiserID != "" {
		return normalizeOptionalUUIDBytes(params.AdvertiserID),
			normalizeOptionalUUIDBytes(params.CampaignID),
			normalizeOptionalUUIDBytes(params.LineItemID), nil
	}
	lineItemID := lineItemBytes
	if params.LineItemID != "" {
		lineItemID = normalizeOptionalUUIDBytes(params.LineItemID)
	}
	if lineItemID == nil {
		return nil, nil, nil, fmt.Errorf("%w: no line item to attribute billable spend", ErrInvalidSettlement)
	}
	row := tx.QueryRowContext(ctx, `SELECT l.line_item_id, l.campaign_id, c.advertiser_id
		FROM line_item l
		JOIN campaign c ON c.tenant_id = l.tenant_id AND c.campaign_id = l.campaign_id
		WHERE l.tenant_id = ? AND l.line_item_id = ?`, s.tenantID, lineItemID)
	if err := row.Scan(&li, &camp, &adv); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, nil, fmt.Errorf("%w: line item attribution not found", ErrInvalidSettlement)
		}
		return nil, nil, nil, fmt.Errorf("resolve billable attribution: %w", err)
	}
	return adv, camp, li, nil
}

// recordUnderflowQuarantine parks a lease/account drift for reconciliation.
func (s *SQLBudgetStore) recordUnderflowQuarantine(ctx context.Context, tx *sql.Tx, params SettlementParams, scopeID string, landed int64) error {
	resBytes, err := normalizeUUIDBytes(params.ReservationID)
	if err != nil {
		return fmt.Errorf("%w: invalid reservation id", ErrInvalidSettlement)
	}
	quarantineID, err := domain.NewUUIDv7()
	if err != nil {
		return fmt.Errorf("create quarantine id: %w", err)
	}
	quarantineBytes, err := hex.DecodeString(quarantineID)
	if err != nil {
		return fmt.Errorf("decode generated UUID: %w", err)
	}
	payloadHash := sha256.Sum256([]byte(fmt.Sprintf("leased_underflow:%s:%s:%d", params.ReservationID, scopeID, landed)))
	if _, err := tx.ExecContext(ctx, `INSERT INTO dsp_notice_quarantine
		(tenant_id, quarantine_id, reservation_id, source_event_key, outcome, reason_code, payload_hash, status, received_at)
		VALUES (?, ?, ?, ?, ?, 'leased_underflow', ?, 'pending', NOW(6))
		ON DUPLICATE KEY UPDATE reason_code = VALUES(reason_code)`,
		s.tenantID, quarantineBytes, resBytes, normalize32Bytes(params.SourceEventKey+":"+scopeID),
		string(params.Outcome), payloadHash[:]); err != nil {
		return fmt.Errorf("record lease underflow quarantine: %w", err)
	}
	return nil
}

// materializeLease creates the settleable lease row for a reservation whose
// budget hold lives in Valkey. It keeps the settlement's foreign key and audit
// trail intact without duplicating the runtime lease bookkeeping in MariaDB.
func (s *SQLBudgetStore) materializeLease(ctx context.Context, tx *sql.Tx, params SettlementParams, demand Demand, now time.Time) ([]byte, string, time.Time, []byte, error) {
	lineItemID, scope, ok := splitScopeID(demand.ScopeID)
	if !ok {
		return nil, "", time.Time{}, nil, fmt.Errorf("%w: cannot attribute scope %q", ErrInvalidSettlement, demand.ScopeID)
	}
	lineItemBytes, err := normalizeUUIDBytes(lineItemID)
	if err != nil {
		return nil, "", time.Time{}, nil, fmt.Errorf("%w: invalid line item in scope %q", ErrInvalidSettlement, demand.ScopeID)
	}
	periodStart := normalizePeriodStart(scope, now)
	// The runtime lease id is shared by every reservation of a scope, so the
	// settleable row is keyed by the reservation instead: one row per
	// reservation and scope, which is also what the settlement FK needs.
	leaseBytes := settlementLeaseID(params.ReservationID, demand.ScopeID)
	if _, err := tx.ExecContext(ctx, `INSERT INTO budget_lease
		(tenant_id, lease_id, line_item_id, budget_scope, period_start, owner_instance, amount_micros,
		 held_micros, settlement_grace_until, status, expires_at)
		VALUES (?, ?, ?, ?, ?, 'settlement', ?, 0, ?, 'settled', ?)
		ON DUPLICATE KEY UPDATE held_micros = 0, status = 'settled'`,
		s.tenantID, leaseBytes, lineItemBytes, scope, periodStart, int64(demand.AmountMicros),
		now.UTC(), now.UTC()); err != nil {
		return nil, "", time.Time{}, nil, fmt.Errorf("materialize settlement lease: %w", err)
	}
	return lineItemBytes, scope, periodStart, leaseBytes, nil
}

// settlementLeaseID derives the stable lease id used for a settlement whose
// budget hold was tracked in Valkey.
func settlementLeaseID(reservationID, scopeID string) []byte {
	digest := sha256.Sum256([]byte("openads.settlement.lease.v1|" + reservationID + "|" + scopeID))
	return digest[:16]
}

// splitScopeID parses "<lineItemID>:<scope>" into its parts.
func splitScopeID(scopeID string) (string, string, bool) {
	lineItemID, scope, ok := strings.Cut(scopeID, ":")
	if !ok || lineItemID == "" || scope == "" {
		return "", "", false
	}
	return lineItemID, scope, true
}

// WinNotice records a non-billable win for delivery attribution. It never
// touches the budget, the spend ledger or the reservation terminal state.
type WinNotice struct {
	ReservationID string
	LineItemID    string
	AuctionID     string
	BidID         string
	ImpID         string
	CreativeID    string
	Currency      string
	OccurredAt    time.Time
}

// RecordWinNotice persists one non-billable win event. Replays are idempotent.
func (s *SQLBudgetStore) RecordWinNotice(ctx context.Context, notice WinNotice) error {
	if notice.BidID == "" {
		return fmt.Errorf("%w: bid id is required", ErrInvalidSettlement)
	}
	eventUUID, err := domain.NewUUIDv7()
	if err != nil {
		return fmt.Errorf("create win event id: %w", err)
	}
	eventBytes, err := hex.DecodeString(eventUUID)
	if err != nil {
		return fmt.Errorf("decode generated UUID: %w", err)
	}
	sourceKey := normalize32Bytes("win:" + s.tenantHex() + ":" + notice.BidID)
	occurredAt := notice.OccurredAt
	if occurredAt.IsZero() {
		occurredAt = time.Now().UTC()
	}

	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return fmt.Errorf("begin win notice transaction: %w", err)
	}
	defer rollbackTx(tx)

	advBytes, campBytes, liBytes, err := s.resolveAttribution(ctx, tx, SettlementParams{
		LineItemID: notice.LineItemID,
	}, nil)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO dsp_delivery_event
		(tenant_id, event_id, source_event_key, event_type, auction_id, bid_id, imp_id,
		 advertiser_id, campaign_id, line_item_id, creative_id, currency, amount_micros,
		 occurred_at, received_at, schema_version)
		VALUES (?, ?, ?, 'win', ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, 1)
		ON DUPLICATE KEY UPDATE received_at = VALUES(received_at)`,
		s.tenantID, eventBytes, sourceKey, notice.AuctionID, notice.BidID, notice.ImpID,
		advBytes, campBytes, liBytes, normalizeOptionalUUIDBytes(notice.CreativeID),
		notice.Currency, occurredAt, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("insert win delivery event: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit win notice: %w", err)
	}
	return nil
}

func (s *SQLBudgetStore) tenantHex() string {
	return hex.EncodeToString(s.tenantID)
}

// quarantineLateNotice parks a notice that arrived after the settlement grace so
// a finance operator can decide on it instead of silently dropping the money.
func (s *SQLBudgetStore) quarantineLateNotice(ctx context.Context, params SettlementParams, reason string) error {
	resBytes, err := normalizeUUIDBytes(params.ReservationID)
	if err != nil {
		return fmt.Errorf("decode late reservation id: %w", err)
	}
	quarantineID, err := domain.NewUUIDv7()
	if err != nil {
		return fmt.Errorf("create late quarantine id: %w", err)
	}
	quarantineBytes, err := hex.DecodeString(quarantineID)
	if err != nil {
		return fmt.Errorf("decode late quarantine id: %w", err)
	}
	payloadHash := sha256.Sum256([]byte(string(params.Outcome) + ":" + params.ReservationID + ":" + params.SourceEventKey))
	_, err = s.db.ExecContext(ctx, `INSERT INTO dsp_notice_quarantine
		(tenant_id, quarantine_id, reservation_id, source_event_key, outcome, reason_code, payload_hash, status, received_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', NOW(6))
		ON DUPLICATE KEY UPDATE reason_code = VALUES(reason_code)`,
		s.tenantID, quarantineBytes, resBytes, normalize32Bytes(params.SourceEventKey),
		string(params.Outcome), reason, payloadHash[:])
	if err != nil {
		return fmt.Errorf("persist late quarantine: %w", err)
	}
	return nil
}

// ReclaimExpiredLeases scans active leases past settlement_grace_until,
// returning the remaining leased risk to budget_account and marking each lease expired.
func (s *SQLBudgetStore) ReclaimExpiredLeases(ctx context.Context, now time.Time) (int, error) {
	// A locking range scan touches live rows in primary-key order and can
	// deadlock with daily/lifetime settlement. Discover candidates without locks.
	rows, err := s.db.QueryContext(ctx, `SELECT lease_id FROM budget_lease
  WHERE tenant_id=? AND status='active' AND settlement_grace_until<=?
  ORDER BY lease_id`, s.tenantID, now.UTC())
	if err != nil {
		return 0, fmt.Errorf("query expired leases: %w", err)
	}
	defer func() { reportRowsError(rows.Close()) }()
	var candidates [][]byte
	for rows.Next() {
		var id []byte
		if err := rows.Scan(&id); err != nil {
			return 0, fmt.Errorf("scan expired lease: %w", err)
		}
		candidates = append(candidates, id)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	reclaimed := 0
	for _, id := range candidates {
		changed, err := s.reclaimExpiredLease(ctx, id, now)
		if err != nil {
			return reclaimed, err
		}
		if changed {
			reclaimed++
		}
	}
	return reclaimed, nil
}

// reclaimExpiredLease holds one lease and its account only. Recheck under the
// exact primary-key lock: renewal or another collector may have won the race.
func (s *SQLBudgetStore) reclaimExpiredLease(ctx context.Context, id []byte, now time.Time) (bool, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, fmt.Errorf("begin reclaim tx: %w", err)
	}
	defer rollbackTx(tx)
	var lineItem []byte
	var scope string
	var period time.Time
	var amount, held int64
	var managed bool
	err = tx.QueryRowContext(ctx, `SELECT line_item_id,budget_scope,period_start,amount_micros,held_micros,runtime_managed
  FROM budget_lease WHERE tenant_id=? AND lease_id=? AND status='active'
  AND settlement_grace_until<=? FOR UPDATE`, s.tenantID, id, now.UTC()).Scan(&lineItem, &scope, &period, &amount, &held, &managed)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("lock expired lease: %w", err)
	}
	unused := amount - held
	if managed {
		unused = held
	}
	if unused > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE budget_account
   SET leased_micros=GREATEST(0,leased_micros-?),version=version+1,updated_at=NOW(6)
   WHERE tenant_id=? AND line_item_id=? AND budget_scope=? AND period_start=?`, unused, s.tenantID, lineItem, scope, period); err != nil {
			return false, fmt.Errorf("reclaim account leased balance: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE budget_lease SET status='expired',held_micros=IF(runtime_managed,0,held_micros)
  WHERE tenant_id=? AND lease_id=?`, s.tenantID, id); err != nil {
		return false, fmt.Errorf("mark lease expired: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit reclaim tx: %w", err)
	}
	return true, nil
}

func normalizePeriodStart(scope string, t time.Time) time.Time {
	if t.IsZero() {
		t = time.Now().UTC()
	}
	if scope == "lifetime" {
		// Lifetime uses 1970-01-01 or specific start date
		return time.Date(1970, time.January, 1, 0, 0, 0, 0, time.UTC)
	}
	// Daily truncates to midnight UTC
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func normalizeUUIDBytes(s string) ([]byte, error) {
	clean := strings.ToLower(strings.ReplaceAll(s, "-", ""))
	if strings.HasPrefix(clean, "res") || strings.HasPrefix(clean, "bid") {
		clean = strings.TrimPrefix(clean, "res")
		clean = strings.TrimPrefix(clean, "bid")
	}
	if len(clean) == 32 {
		b, err := hex.DecodeString(clean)
		if err == nil {
			return b, nil
		}
	}
	// Fallback to deterministic hash for non-standard test IDs
	digest := sha256.Sum256([]byte(s))
	return digest[:16], nil
}

func normalizeOptionalUUIDBytes(s string) []byte {
	if s == "" {
		return make([]byte, 16)
	}
	b, err := normalizeUUIDBytes(s)
	if err != nil {
		digest := sha256.Sum256([]byte(s))
		return digest[:16]
	}
	return b
}

func normalize32Bytes(s string) []byte {
	clean := strings.ToLower(strings.TrimSpace(s))
	if len(clean) == 64 {
		b, err := hex.DecodeString(clean)
		if err == nil && len(b) == 32 {
			return b
		}
	}
	digest := sha256.Sum256([]byte(s))
	return digest[:]
}

func rollbackTx(tx *sql.Tx) {
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		slog.Warn("rollback DSP budget transaction", "error", err)
	}
}

func closeConnection(conn *sql.Conn) {
	if err := conn.Close(); err != nil && !errors.Is(err, sql.ErrConnDone) {
		slog.Warn("close DSP budget connection", "error", err)
	}
}

func reportRowsError(err error) {
	if err != nil {
		slog.Warn("close DSP budget query", "error", err)
	}
}
