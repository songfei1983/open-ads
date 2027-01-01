//go:build frequencylive && budgetpair && consentlive && frequencybridge

package lease

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"
)

// ErrRuntimePending prevents dispatch from an old SQL success and stale live hold.
var ErrRuntimePending = errors.New("runtime settlement pending")

// ChargeFence ties the authenticated allocation receipt to a verified, already
// committed historical impression. It cannot open a grant for reuse.
type ChargeFence struct {
	Hold, Receipt, Fact [32]byte
	Lookup              bool
}

// ChargeSynthetic uses the original runtime pair procedure and ledger writer.
// No fallback to ordinary settlement or release on unknown outcomes.
func (s *SQLBudgetStore) ChargeSynthetic(ctx context.Context, p SettlementParams, f ChargeFence) error {
	pair := pairFor(p)
	id, err := normalizeUUIDBytes(p.ReservationID)
	if err != nil || pair == nil || !s.validCharge(p) {
		return ErrInvalidSettlement
	}
	opts := &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	proof := chargeProof + " FOR UPDATE"
	if f.Lookup {
		opts = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
		proof = chargeProof
	}
	tx, err := s.db.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer rollbackTx(tx)
	var one int
	if err = tx.QueryRowContext(ctx, proof, s.tenantID, p.ReservationID, pair.item, p.AuctionID, p.BidID, p.ImpID, f.Hold[:], f.Receipt[:], p.EventID, f.Fact[:], p.OccurredAt.UnixNano()).Scan(&one); err != nil {
		return ErrInvalidSettlement
	}
	trace := s.SettlementMetrics.Start(true)
	st := settlementTx{store: s, tx: tx, params: p, reservationID: id, source: normalize32Bytes(p.SourceEventKey), currency: p.Currency, now: time.Now().UTC(), trace: &trace}
	return st.chargePinned(ctx, pair, f.Lookup)
}

const chargeProof = `SELECT 1 FROM fc_attempt a JOIN fc_issue x USING(tenant,opportunity,bid,reservation,ticket,receipt)
 JOIN fc_prepared p USING(tenant,opportunity,reservation,hold_digest,risk)
 JOIN fc_hold h ON h.tenant=a.tenant AND h.opportunity=a.opportunity AND h.receipt=a.hold_digest
 AND h.auction=a.auction AND h.bid=a.bid AND h.imp=a.imp
 JOIN fc_fact f ON f.tenant=h.tenant AND f.opportunity=h.opportunity
 JOIN frequency_inbox i ON i.tenant=LOWER(HEX(a.tenant)) AND i.ticket=LOWER(HEX(a.ticket)) AND i.hold_digest=a.hold_digest
 WHERE a.tenant=? AND a.reservation=? AND p.line_id=? AND a.auction=UNHEX(?) AND a.bid=UNHEX(?) AND a.imp=UNHEX(?)
 AND a.hold_digest=? AND a.receipt=? AND f.event_id=UNHEX(?) AND f.source_digest=? AND f.fact_at=?
 AND i.received AND i.consumed AND i.closed AND a.phase='ready' AND a.risk=7 AND h.phase='committed' AND f.kind='accepted'`

func (st *settlementTx) chargePinned(ctx context.Context, pair *runtimePair, lookup bool) error {
	tx, tenant, p := st.tx, st.store.tenantID, st.params
	var n int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM budget_reservation_settlement WHERE tenant_id=? AND reservation_id=?", tenant, st.reservationID).Scan(&n); err != nil {
		return err
	}
	nBefore := n
	if lookup && n != 2 {
		return ErrReservationConflict
	}
	if n == 0 {
		if _, err := tx.ExecContext(ctx, "INSERT INTO fc_charge_gate VALUES(CONNECTION_ID(),?,?,?,?)", tenant, pair.item, pair.daily, pair.lifetime); err != nil {
			return err
		}
		if err := st.settlePair(ctx, pair); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM fc_charge_gate WHERE session_id=CONNECTION_ID()"); err != nil {
			return err
		}
		if err := st.recordBillable(ctx, pair.item); err != nil {
			return err
		}
	}
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM budget_reservation_settlement r
 JOIN dsp_delivery_event e USING(tenant_id,source_event_key)
 JOIN advertiser_spend_ledger l ON l.tenant_id=e.tenant_id AND l.source_event_id=e.event_id AND l.line_item_id=e.line_item_id
 WHERE r.tenant_id=? AND r.reservation_id=? AND r.source_event_key=? AND r.outcome=? AND r.actual_amount_micros=7
 AND r.reserved_max_micros=7 AND r.lease_id=IF(r.budget_scope='daily',?,?)
 AND e.event_id=UNHEX(?) AND e.line_item_id=? AND e.auction_id=? AND e.bid_id=? AND e.imp_id=?
 AND e.amount_micros=7 AND l.amount_micros=7 AND l.entry_type='billable' AND l.currency='USD'`,
		tenant, st.reservationID, st.source, p.Outcome, pair.daily, pair.lifetime, p.EventID, pair.item, p.AuctionID, p.BidID, p.ImpID).Scan(&n)
	if err != nil || n != 2 {
		return ErrReservationConflict
	}
	if !lookup && nBefore != 0 {
		return ErrRuntimePending
	}
	return tx.Commit()
}

func (s *SQLBudgetStore) validCharge(p SettlementParams) bool {
	if p.Outcome != OutcomeBillable || p.ActualAmount != 7 || p.Demands[0].AmountMicros != 7 || p.Currency != "USD" || p.TenantID != hex.EncodeToString(s.tenantID) || p.OccurredAt.IsZero() || len(p.SourceEventKey) != 64 || p.LineItemID != "" || p.AdvertiserID != "" || p.CampaignID != "" || p.CreativeID != "" {
		return false
	}
	for _, d := range p.Demands {
		if p.LeaseIDs[d.ScopeID] != SyntheticLeaseID(p.ReservationID, d.ScopeID) {
			return false
		}
	}
	return true
}
